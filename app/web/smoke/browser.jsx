// smoke/browser.jsx — mount whole pages in a REAL browser and fail on a crash.
//
// The SSR check next door renders components without ever running an effect, which
// is the half of a page most likely to throw: a mount fetch, a WebSocket, a
// useEffect that dereferences state the first render left null. A page that blanks
// on the way in passes that check and fails for the user.
//
// So this one mounts the page component the way App does, with fetch and WebSocket
// stubbed so nothing leaves the process, and records anything React or the browser
// reports. Failures land in the DOM and in document.title, so a headless
// --dump-dom is enough to read them — no devtools protocol needed.
// The app's own stylesheet: layout checks below measure real heights, and a Tailwind class
// with no CSS behind it measures nothing.
import '../src/index.css'
import { createRoot } from 'react-dom/client'
import { StrictMode, Component, useState } from 'react'
import { PageVisibleProvider } from '../src/lib/usePolling.jsx'
import { TerminalProvider } from '../src/terminal/TerminalProvider.jsx'
import OperatorDebugger from '../src/pages/OperatorDebugger.jsx'
import { OpdSocket, driveOpDebugger, opdPayload } from './opd-browser.jsx'
import CoreDumpAnalyzer from '../src/pages/CoreDumpAnalyzer.jsx'
import { CoresHome } from '../src/components/coredump/Open.jsx'
import { FIX_CORES, FIXTURE_API } from '../src/lib/coreFixtures.js'
import SampleCode from '../src/pages/SampleCode.jsx'
import OperatorSummary from '../src/pages/OperatorSummary.jsx'
import LogSummary from '../src/pages/LogSummary.jsx'
import FTDCSummary from '../src/pages/FTDCSummary.jsx'
import StalkSummary from '../src/pages/StalkSummary.jsx'
import PacketInspector from '../src/pages/PacketInspector.jsx'
import pktViewsFx from './pkt-views.json'
import { ReadingViews as PktReadingViews } from '../src/components/packets/ReadingViews.jsx'
import { ChainPanel as PktChainPanel } from '../src/components/packets/ChainPanel.jsx'
import { RecipePanel as PktRecipePanel } from '../src/components/packets/RecipePanel.jsx'
import { ExpectReport as PktExpectReport } from '../src/components/packets/ExpectReport.jsx'
import { TryIt as PktTryIt } from '../src/components/packets/TryIt.jsx'
import { Compare as PktCompare } from '../src/components/packets/Compare.jsx'
import K8sStates from '../src/pages/K8sStates.jsx'
import statesBoard from './k8s-board.json'
import { openInExplorer } from '../src/components/dbx/OpenInExplorer.jsx'
import { evidenceTab } from '../src/lib/dbxOpen.js'
import DatabaseExplorer from '../src/pages/DatabaseExplorer.jsx'
import Scratchboard from '../src/pages/Scratchboard.jsx'
import StackDesigner, { ContextMenu, podMenuEntries, StackEditor } from '../src/pages/StackDesigner.jsx'
import { AuthContext } from '../src/auth/AuthProvider.jsx'
import stackDesign from './stack-design.json'
import pxcDesign from './stack-pxc-proxysql-pmm.json'
import { Help, Hint } from '../src/components/Tooltip.jsx'
import { SettingsCtx } from '../src/settings/SettingsProvider.jsx'
import { ThemeProvider } from '../src/theme/ThemeProvider.jsx'
import { IconRail } from '../src/components/Shell.jsx'
import { TargetPicker } from '../src/components/TargetPicker.jsx'
import { Field } from '../src/components/ui.jsx'
import { getSharedTarget, setSharedTarget } from '../src/lib/sharedTarget.js'
import { PanelTabs } from '../src/components/PanelTabs.jsx'
import { hideNoVNCBar } from '../src/browser/BrowserProvider.jsx'
import { DockProvider, DockArea, DockPanel, DockMenu, useDock } from '../src/dock/Dock.jsx'
import { NAV, AccountMenu } from '../src/App.jsx'
import { driveStackPasswords } from './stack-passwords.jsx'
import { drivePages } from './pages-drive.jsx'

const failures = []
const record = (what, err) => failures.push(`${what}: ${err?.message || err}\n${(err?.stack || '').split('\n').slice(1, 4).join('\n')}`)

addEventListener('error', (e) => record('window.onerror', e.error || e.message))
addEventListener('unhandledrejection', (e) => record('unhandled rejection', e.reason))

// The API, stubbed. Shapes come from the same fixtures the SSR check uses, so a
// page gets a target list it will actually try to render rather than an empty one.
const gdbTarget = {
  stackId: 1, stackName: 'crash lab', nodeId: 'lc1', label: 'linuxclient1',
  hostname: 'linuxclient1', os: 'oraclelinux', osVersion: '8',
  product: 'ps', major: '8.0', version: '8.0.16-7.1',
  binary: '/sysroot/mysqld', binaryFrom: 'mounted', buildId: '3f2a9c', hasSymbols: true,
  coreDir: '/srv/coredumps/db7/cores', libDir: '/srv/coredumps/db7/libs', status: 'ready',
}
const statesTarget = { stackId: 8, frameId: 'f1', stackName: 'lab', label: 'k3d-00', operator: 'pg', namespace: 'pg' }

// Sample Client Code mounts with a node, an endpoint and a generated project already in hand —
// which is the state where its effects actually do something (the dependent selects snap,
// and the generate request fires on every change to the selection).
const sampleNode = {
  stackId: 1, stackName: 'lab', nodeId: 'lc1', label: 'linuxclient1',
  fqdn: 'linuxclient1.example.net', os: 'oraclelinux', osVersion: '9', targets: 1,
}
const sampleTarget = {
  id: 'ps1', label: 'ps-01', engine: 'mysql', kind: 'ps', product: 'Percona Server for MySQL',
  major: '8.4', host: 'ps-01.example.net', port: 3306, user: 'app', database: 'dbcanvas',
  role: 'primary', tls: { mode: 'verify', ca: '/etc/pki/ca-trust/source/anchors/dbcanvas-ca.crt', why: 'signed by the stack CA' },
}
const sampleCatalog = {
  scenarios: [{ id: 'crud', label: 'Full CRUD', blurb: 'Create, read, update and delete in sequence.' }],
  databases: [{
    id: 'mysql', label: 'MySQL family', blurb: '',
    clients: [{
      id: 'python/mysql-connector', language: 'python', languageLabel: 'Python',
      client: 'mysql-connector', label: 'mysql-connector-python', summary: "Oracle's own Python driver.",
      runtime: 'python', scenarios: ['crud'], requires: ['Python 3 (with pip and venv)'],
      deps: [{ manager: 'pip', name: 'mysql-connector-python', license: 'GPL-2.0-only WITH Universal-FOSS-Exception-1.0', url: 'https://example.invalid' }],
    }],
  }],
}
const sampleGenerated = {
  sample: 'mysql/python/mysql-connector/crud',
  title: 'Python — mysql-connector-python · Full CRUD',
  explain: 'This example uses Python mysql-connector-python to connect to ps-01 over TLS.',
  target: sampleTarget, dir: '/root/dbcanvas-samples/mysql-python-mysql-connector-crud',
  files: [{ name: 'crud.py', lang: 'python', body: 'import mysql.connector\n' }],
  plan: { dir: '/root/dbcanvas-samples/x', system: [], deps: [], prepare: [], run: { show: 'python crud.py' } },
  runCmd: '/root/dbcanvas-samples/.venv/bin/python crud.py',
  deps: sampleCatalog.databases[0].clients[0].deps,
  requires: ['Python 3 (with pip and venv)'],
}

// The Database Explorer's mount chain is dependent fetches all the way down —
// connections, then the opened connection's databases, then that database's schemas
// and objects — and every one runs in an effect. A stub that answered [] would mount
// an empty tree and check nothing, so this is the shape the server actually returns.
const dbxConnection = {
  id: '1~n~pg1', stackId: 1, stackName: 'lab', nodeId: 'pg1', label: 'pg-01',
  engine: 'postgres', kind: 'pg', product: 'PostgreSQL', version: '16', group: 'PostgreSQL',
  role: 'primary', preferred: true, host: 'pg-01.example.net', port: 5432, status: 'running',
  user: 'postgres', transport: 'network',
  capabilities: { sql: true, explain: true, schemas: true, charts: true, schemaBrowser: true, editableRows: true, queryCancel: true, multiResult: true },
}
const dbxPMM = {
  ...dbxConnection, id: '1~ppg~pmm1', label: 'pmm-01 · PostgreSQL — PMM Internal',
  product: 'PMM Internal — Read Only', group: 'PMM Server', readOnly: true,
  policy: 'pmm-internal', transport: 'exec',
  warning: 'These databases are used internally by PMM. Modifying PMM internal data may corrupt or break the PMM installation.',
  capabilities: { ...dbxConnection.capabilities, editableRows: false },
}

// The Packets reading views read the lab's slow login (smoke/pkt-views.json).
const pktViewPayload = (url) => {
  const fx = pktViewsFx
  if (url.includes('/pktinspect/captures/lab/ladder')) return fx.ladderOpen
  if (url.includes('/pktinspect/captures/lab/chains/')) return fx.chain0
  if (url.includes('/pktinspect/captures/lab/chains')) return fx.chains
  if (url.includes('/pktinspect/captures/lab/findings')) return fx.findings
  if (url.includes('/pktinspect/captures/lab/overview')) return fx.overview
  if (url.includes('/pktinspect/captures/lab/exchanges')) {
    // The lab's exchanges, as far as the ladder rows tell them: enough to find a frame's.
    const exchanges = fx.ladderOpen.rows.filter((r) => r.kind === 'exchange')
      .map((r) => ({ id: r.exchange, chain: r.chain, kind: r.label.startsWith('LDAP connection') ? 'connection' : 'command', label: r.label, frames: r.frames, start: r.t, end: r.end, durMs: r.durMs }))
    return { exchanges, matched: exchanges.length }
  }
  if (url.includes('/pktinspect/captures/lab/expect')) return fx.expect
  if (url.includes('/pktinspect/captures/lab2')) return { ...fx.capture, id: 'lab2', comparedWith: 'lab', tryIt: { node: 'intranet-01', delayMs: 200, state: 'removed' } }
  if (url.includes('/pktinspect/recipes/')) return fx.recipe
  if (url.includes('/pktinspect/recipes')) return fx.recipes
  return null
}
const payloadFor = (url) => {
  const pv = url.includes('/pktinspect/') ? pktViewPayload(url) : null
  if (pv) return pv
  const od = opdPayload(url)
  if (od) return od
  if (url.includes('/dbexplorer/connections') && url.includes('/databases')) {
    return { nodes: [{ id: 'shop', name: 'shop', kind: 'database', hasChildren: true, bytes: 40960 }] }
  }
  if (url.includes('/dbexplorer/connections') && url.includes('/schemas')) {
    return { nodes: [{ id: 'public', name: 'public', kind: 'schema', hasChildren: true }] }
  }
  if (url.includes('/dbexplorer/connections') && url.includes('/objects')) {
    return { nodes: [{ id: 'orders', name: 'orders', kind: 'table', folder: 'Tables', hasChildren: true, rows: 1234 }], folders: ['Tables', 'Views'], more: false }
  }
  if (url.includes('/dbexplorer/connections')) {
    return {
      pmmWarning: dbxPMM.warning,
      stacks: [{
        stackId: 1, stackName: 'lab', connections: 2,
        groups: [
          { name: 'PostgreSQL', engine: 'postgres', connections: [dbxConnection] },
          { name: 'PMM Server', engine: 'postgres', connections: [dbxPMM] },
        ],
      }],
    }
  }
  if (url.includes('/dbexplorer/params')) return { values: {} }
  if (url.includes('/dbexplorer/history')) {
    return [{ id: 1, at: '2026-09-12T10:00:00Z', connectionId: dbxConnection.id, connection: 'lab · pg-01', engine: 'postgres', database: 'shop', statement: 'SELECT 1', durationMs: 4.2, rowCount: 1, success: true }]
  }
  if (url.includes('/dbexplorer/saved')) {
    return [{ id: 1, name: 'top orders', engine: 'postgres', statement: 'SELECT 1', createdAt: '2026-09-12T10:00:00Z' }]
  }
  // Before /stacks: a node-scoped Sample Client Code path contains both.
  if (url.includes('/samplecode/catalog')) return sampleCatalog
  if (url.includes('/samplecode/nodes')) return { nodes: [sampleNode] }
  if (url.includes('/samplecode/targets')) {
    return { targets: [sampleTarget], clientCerts: ['alice'], os: 'oraclelinux', caPath: sampleTarget.tls.ca }
  }
  if (url.includes('/samplecode/generate')) return sampleGenerated
  if (url.includes('/k3d/states/targets')) return { targets: [statesTarget] }
  if (/\/k8sstates\/sources/.test(url)) return { live: [{ ...statesTarget, src: `live:${statesTarget.stackId}/${statesTarget.frameId}` }], clusters: [], captures: [], uploads: [] }
  // The states board also offers kept captures as a source, so the mount fetches them.
  if (url.includes('/opsummary/dumps')) return { dumps: [{ id: 2, cluster: 'k3d-00-s9', capturedAt: '2026-09-12T15:39:39Z' }] }
  if (url.includes('/k3d/states/logs')) return { text: '2026-09-12T10:00:00Z starting\n', container: 'pxc', readAt: '2026-09-12T10:00:00Z' }
  if (url.includes('/k3d/states/manifest')) return { yaml: 'apiVersion: v1\nkind: Pod\n', readAt: '2026-09-12T10:00:00Z' }
  if (url.includes('/k8sstates/board')) return statesBoard
  if (url.includes('/gdb/targets')) return { targets: [gdbTarget] }
  if (url.includes('/cores')) return { cores: [] }
  if (url.includes('/files')) return { files: [], entries: [] }
  if (url.includes('/breakpoints')) return { breakpoints: [] }
  // The stack the editor opens (driveStackEditor below): a deployed Intranet + PostgreSQL, the
  // design saved from a real stack, with nothing for a redeploy to do.
  if (url.includes('/api/stacks/77/validate')) return { ok: true, issues: [{ level: 'warning', message: 'pg-01 keeps its WAL for a day', subject: 'n-pg-01' }, { level: 'info', message: 'The stack has no PMM' }] }
  if (url.includes('/api/stacks/77/deploy/preview')) return { remove: [], create: [], recreate: [], rebuild: [], join: [], refused: [], unchanged: 2 }
  // Shapes copied from a live server, so the editor's panels get what they really get.
  if (url.includes('/api/stacks/77/alerts')) return { alerts: [], intervalSec: 30, rules: { down: true, replication: true, failover: true, lagSec: 30, diskPct: 85, connPct: 90, trxSec: 600, lockWaitSec: 30, deadlock: true, notify: true } }
  if (url.includes('/api/stacks/77/history')) return { alerts: [], events: [], intervalSec: 30, minutes: 60, samples: {} }
  if (url.includes('/api/stacks/77/live')) return { nodes: {} }
  if (url.includes('/api/stacks/77/nodes/n-pg-01/activity')) return { engine: 'postgres', atMs: Date.now(), costMs: 3, sessions: [], waits: [] }
  // A draft made from the "PXC + ProxySQL + PMM" template: wider than the canvas at 100%.
  if (/\/api\/stacks\/78$/.test(url)) return { id: 78, name: 'fit-check', ownerId: 1, status: 'draft', ttl: '4h', design: pxcDesign, deployments: [] }
  if (url.includes('/api/stacks/78/')) return url.includes('validate') ? { ok: true, issues: [] } : {}
  if (/\/api\/stacks\/77$/.test(url)) {
    return { id: 77, name: 'smoke-stack', ownerId: 1, status: 'deployed', ttl: '4h', expiresAt: '2099-01-01T00:00:00Z',
      design: stackDesign, deployments: stackDesign.nodes.map((n) => ({ stackId: 77, nodeId: n.id, state: 'running', config: {} })) }
  }
  // The Stacks home page: a running stack, one with an open alert and a failed node, a draft.
  if (url.includes('/api/stacks?detail=1')) return homeStacks
  if (url.includes('/api/stacks/overview')) {
    return { minutes: 60, host: { cpuPct: 34, memUsed: 9.7 * 2 ** 30, memTotal: 76 * 2 ** 30, diskUsed: 118 * 2 ** 30, diskTotal: 460 * 2 ** 30 },
      stacks: { 1: { load: [10, 14, 12, 30, 22, 18], alerts: [] }, 2: { load: [40, 60, 55], alerts: [{ nodeId: 'ps1', kind: 'lag', severity: 'warning', title: 'ps-02 is 41 s behind', openedAt: 5 }] }, 3: { load: [], alerts: [] } } }
  }
  if (url.includes('/api/notifications')) return { items: [{ id: 1, type: 'stack.deployed', severity: 'success', title: 'Deployment complete', body: 'lab: 3 nodes running.', stackId: 1, createdAt: '2026-11-27T10:00:00Z' }], unread: 1 }
  if (url.includes('/stacks')) return { stacks: [] }
  if (url.includes('/bundles')) return { bundles: [] }
  if (url.includes('/archives')) return { archives: [] }
  if (url.includes('/dumps')) return { dumps: [] }
  if (url.includes('/captures')) return { captures: [] }
  if (url.includes('/settings')) return { theme: 'dark' }
  // Default to an ARRAY. Most list endpoints return a bare JSON array, and an
  // object here invents crashes the app does not have: /api/ftdc/targets returns
  // [] and a {} stub made FTDCSummary's nodes.map throw. A check that cries wolf
  // gets ignored, which costs more than the check is worth.
  return []
}
window.fetch = (input) => {
  const url = typeof input === 'string' ? input : input?.url || ''
  return Promise.resolve({
    ok: true, status: 200, headers: { get: () => 'application/json' },
    json: () => Promise.resolve(payloadFor(url)),
    text: () => Promise.resolve(JSON.stringify(payloadFor(url))),
  })
}
// Nothing may open a socket: a page that reconnects on close would spin forever.
class DeadSocket {
  constructor(url) {
    if (String(url).includes('/opdebug/ws')) return new OpdSocket()
    this.readyState = 3
    // The states board is followed over its socket: it gets its first two messages, and nothing after.
    if (String(url).includes('/k8sstates/ws')) {
      setTimeout(() => [{ type: 'hello', src: 'live:8/f1', you: 1, state: 'watching', viewers: [] }, { type: 'board', board: statesBoard }]
        .forEach((m) => this.onmessage?.({ data: JSON.stringify(m) })), 0)
    }
  }
  send() {} close() {} addEventListener() {} removeEventListener() {}
}
window.WebSocket = DeadSocket
window.EventSource = class { constructor() {} close() {} addEventListener() {} }

class Boundary extends Component {
  constructor(p) { super(p); this.state = { err: null } }
  static getDerivedStateFromError(err) { return { err } }
  componentDidCatch(err) { record(`<${this.props.name}> threw during render`, err) }
  render() { return this.state.err ? null : this.props.children }
}

function PacketViewsMount() {
  const cap = { ...pktViewsFx.capture, id: 'lab', recipe: 'slow-dependency', comparedWith: 'lab2', action: { kind: 'login', state: 'done', passwordGiven: true } }
  const [view, setView] = useState('')
  const [chain, setChain] = useState(0)
  return (
    <div>
      <PktRecipePanel taps={[]} recipe="slow-dependency" setRecipe={() => {}} onPlan={() => {}} />
      <PktExpectReport cap={cap} />
      <PktCompare cap={cap} onOpen={() => {}} />
      <PktTryIt cap={{ ...cap, comparedWith: '' }} onStarted={() => {}} />
      {['ladder', 'waterfall', 'map'].map((v) => (
        <PktReadingViews key={v} cap={cap} view={view || v} setView={setView} table={null} onPickFrame={() => {}}
          chainId={chain} onOpenChain={setChain} onCloseChain={() => setChain(null)} />
      ))}
      {chain !== null && <PktChainPanel capId="lab" cid={chain} onClose={() => setChain(null)} onPickFrame={() => {}} onTryIt={() => {}} />}
    </div>
  )
}

const soon = new Date(Date.now() + 30 * 60e3).toISOString()
const homeStacks = [
  { id: 1, name: 'lab', status: 'deployed', ttl: '4h', expiresAt: soon, createdAt: '2026-11-27T09:00:00Z', labels: { team: 'dba' }, nodes: { total: 3, running: 3, error: 0 }, types: { ps: 2, intranet: 1 } },
  { id: 2, name: 'repl', status: 'deployed', ttl: '24h', expiresAt: '2099-01-01T00:00:00Z', createdAt: '2026-11-27T09:00:00Z', nodes: { total: 4, running: 3, error: 1 }, types: { psmdb: 3, intranet: 1 } },
  { id: 3, name: 'draft', status: 'draft', ttl: '24h', createdAt: '2026-11-27T09:00:00Z', nodes: { total: 0, running: 0, error: 0 }, types: {} },
]
const PAGES = [
  ['Scratchboard', Scratchboard],
  ['OperatorDebugger', OperatorDebugger],
  ['CoreDumpAnalyzer', CoreDumpAnalyzer],
  // Sample Client Code's mount chain is four dependent fetches deep — nodes, then that node's
  // endpoints, then a generate for the selection the snapping effects settled on — and
  // every one of them runs in an effect, which SSR never executes.
  ['SampleCode', SampleCode],
  ['OperatorSummary', OperatorSummary],
  ['LogSummary', LogSummary],
  ['FTDCSummary', FTDCSummary],
  ['StalkSummary', StalkSummary],
  ['PacketInspector', PacketInspector],
  // The Packets reading views on an open capture of three taps: every view's fetch runs in
  // an effect, which the SSR check never executes.
  ['PacketViews', PacketViewsMount],
  // The states canvas polls on a timer and draws from a live sample, so mounting it here is
  // the only check that its effects — the poll, the highlight clock, the wheel listener —
  // survive StrictMode's double invocation.
  ['K8sStates', K8sStates],
  // The Explorer mounts an IDE layout over a lazily-expanded tree: the connection
  // list, then a connection's databases, then that database's schemas and objects,
  // each fetched from an effect that SSR never runs.
  ['DatabaseExplorer', DatabaseExplorer],
  // The Stacks home page: the list, the overview's load lines and alerts, the side column.
  ['StackDesigner', StackDesigner],
]

// Mounted the way App mounts a tab: inside the terminal + page-visible providers,
// visible, in StrictMode — which double-invokes effects, so an effect that cannot
// run twice is caught here too.
for (const [name, Page] of PAGES) {
  const host = document.createElement('div')
  host.id = `page-${name}`
  document.body.appendChild(host)
  try {
    createRoot(host).render(
      <StrictMode>
        <TerminalProvider>
          <PageVisibleProvider visible>
            <Boundary name={name}><Page /></Boundary>
          </PageVisibleProvider>
        </TerminalProvider>
      </StrictMode>,
    )
  } catch (err) {
    record(`<${name}> threw while mounting`, err)
  }
}

// The drives below wait fixed times for what they open. They start once the pages above are drawn: on
// a busy machine that alone takes longer than the first of those waits.
for (let i = 0, calm = 0; i < 100 && calm < 3; i++) {
  const t = performance.now()
  await new Promise((r) => setTimeout(r, 20))
  calm = performance.now() - t < 40 ? calm + 1 : 0
}

// ---------------------------------------------------------------- the pod console
//
// The one piece of UI in this app that only exists at hover time: the pod console's
// menu is four levels deep and its contents are FETCHED when the submenu opens, so
// neither the SSR check next door (no effects, no pointer) nor a --dump-dom of a
// mounted page can see any of it. Driving it with real mouse events in a real
// browser is the only way to find out that a namespace row opens a pod row, that a
// panel three levels in is on screen rather than clipped away inside its scrolling
// parent, and that the leaf actually calls back with all four parts.
const PODS = [
  { namespace: 'default', name: 'cluster1-pxc-0', phase: 'Running', containers: [
    { name: 'pxc', state: 'running', ready: true, clients: ['mysql'] },
    { name: 'pxc-init', state: 'terminated', ready: true, init: true },
  ] },
  { namespace: 'kube-system', name: 'coredns-abc', phase: 'Running', containers: [
    { name: 'coredns', state: 'running', ready: true },
  ] },
]
let menuDone = false
async function drivePodMenu() {
  const picked = []
  let fetches = 0
  const host = document.createElement('div')
  document.body.appendChild(host)
  createRoot(host).render(
    <ContextMenu
      menu={{ x: 40, y: 40 }}
      onClose={() => {}}
      actions={[{
        label: 'Enter pod console',
        key: 'pods:k3s-01',
        empty: 'No pods',
        items: () => { fetches++; return Promise.resolve(podMenuEntries(PODS, (p) => picked.push(p))) },
      }]}
    />,
  )
  const tick = () => new Promise((r) => setTimeout(r, 20))
  // A submenu row's button holds its label, its child count and a chevron, so the
  // label is the first span when there is one and the whole button when there is not.
  const label = (b) => (b.querySelector('span') || b).textContent.trim()
  const row = (text) => [...document.querySelectorAll('button')].find((b) => label(b) === text)
  // React renders concurrently and the submenu's items arrive from a promise, so
  // every step waits for its row rather than assuming one turn was enough.
  const waitRow = async (text) => {
    for (let i = 0; i < 40; i++) {
      const el = row(text)
      if (el) return el
      await tick()
    }
    throw new Error(`no menu row "${text}" (have: ${[...document.querySelectorAll('button')].map(label).join(' | ')})`)
  }
  const open = async (text) => {
    const el = await waitRow(text)
    el.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))
    await tick()
    return el
  }

  await open('Enter pod console')
  await open('default')
  await open('cluster1-pxc-0')
  // A container that is not running is offered and refused, not hidden.
  const init = await waitRow('pxc-init · init')
  if (!init || !init.disabled) throw new Error('the terminated init container should be shown and disabled')
  await open('pxc')

  // Five panels are open at once — the root plus one per level — which is the whole
  // claim the nesting makes. (Where each one SITS is menuPos/submenuPos's business
  // and is checked off-browser next door; this harness loads no stylesheet, so
  // nothing here is laid out where a user would see it.)
  const panels = document.querySelectorAll('[data-menu-panel]')
  if (panels.length !== 5) throw new Error(`expected 5 open panels (root + 4 levels), found ${panels.length}`)

  // A database container leads with its own client, above the shells: this is the row
  // somebody opening a console on a pxc container came for, and it is a leaf like any
  // other — the whole address, with `mysql` as the last part.
  ;(await waitRow('mysql')).click()
  if (picked.length !== 1) throw new Error(`the client leaf called back ${picked.length} times`)
  const wantClient = { namespace: 'default', name: 'cluster1-pxc-0', container: 'pxc', shell: 'mysql' }
  if (JSON.stringify(picked[0]) !== JSON.stringify(wantClient)) throw new Error(`picked ${JSON.stringify(picked[0])}`)

  // The shells are still under it, and still reachable — the client row is an addition
  // to that menu, not a replacement for it.
  await open('Enter pod console')
  await open('default')
  await open('cluster1-pxc-0')
  await open('pxc')
  ;(await waitRow('bash')).click()
  if (picked.length !== 2) throw new Error(`the shell leaf called back ${picked.length - 1} times`)
  const want = { namespace: 'default', name: 'cluster1-pxc-0', container: 'pxc', shell: 'bash' }
  if (JSON.stringify(picked[1]) !== JSON.stringify(want)) throw new Error(`picked ${JSON.stringify(picked[1])}`)

  // Hovering off the row and back on it must not ask the cluster again: the cache
  // lives as long as the open menu, and dies with it.
  await open('Enter pod console')
  if (fetches !== 1) throw new Error(`the pod list was fetched ${fetches} times in one open of the menu`)
  menuDone = true
}
drivePodMenu().catch((err) => record('pod console menu', err))

// ------------------------------------------------------------------ the tooltip switch
//
// Whether a bubble appears is the one thing about Settings → Tooltips that no SSR check
// can see: the bubble is portalled on hover, after a delay, from a rect measured off the
// live trigger. The render check next door can only prove the "?" is or is not in the
// markup — this proves that hovering it does, and then does not, produce a tooltip.
let tipsDone = false
async function driveTooltipSwitch() {
  const mount = (tooltips) => {
    const host = document.createElement('div')
    document.body.appendChild(host)
    createRoot(host).render(
      <SettingsCtx.Provider value={{ settings: { tooltips }, save: async () => {}, system: {}, saveSystem: async () => {}, loaded: true }}>
        <Help text="what this control is for" />
      </SettingsCtx.Provider>,
    )
    return host
  }
  // Longer than Tooltip's own OPEN_DELAY, which is what the hover is waiting out.
  const settle = () => new Promise((r) => setTimeout(r, 260))
  // `pointerover`, not `pointerenter`: React emulates onPointerEnter from the bubbling
  // pair at the root, and enter does not bubble — the same reason the pod menu driver
  // above dispatches mouseover.
  const hover = async (host) => {
    const btn = host.querySelector('button')
    if (btn) btn.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'mouse' }))
    await settle()
    return btn
  }

  const onHost = mount('on')
  await settle()
  const onBtn = await hover(onHost)
  if (!onBtn) throw new Error('tooltips on: no "?" to hover')
  // Hovered again if there is no bubble: the checks run side by side, and the menu finder's
  // Escape on the window closes any open tooltip (Tooltip.jsx), sometimes this one.
  let bubble = document.querySelector('[role="tooltip"]')
  for (let i = 0; !bubble && i < 5; i++) {
    onBtn.dispatchEvent(new PointerEvent('pointerout', { bubbles: true, pointerType: 'mouse' }))
    await hover(onHost)
    bubble = document.querySelector('[role="tooltip"]')
  }
  if (!bubble) throw new Error('tooltips on: hovering the "?" produced no bubble')
  if (!bubble.textContent.includes('what this control is for')) {
    throw new Error(`the bubble says ${bubble.textContent}`)
  }

  const offHost = mount('off')
  await settle()
  if (offHost.querySelector('button')) throw new Error('tooltips off: the "?" is still there')
  if (offHost.textContent.trim() !== '') throw new Error(`tooltips off left ${offHost.textContent}`)
  tipsDone = true
}
driveTooltipSwitch().catch((err) => record('tooltip switch', err))

// ---------------------------------------------------------------- the states board fills
//
// The board went out as a letterbox: the page asks for h-full, and in a parent with no
// height of its own that resolves to nothing, so the whole canvas collapsed to the height of
// one row of cards. Nothing in an SSR render can see that — heights only exist in a browser
// — so the check is here: give the page a container of a known height and measure what the
// board actually got.
let fillDone = false
async function driveBoardFill() {
  const host = document.createElement('div')
  host.id = 'states-fill'
  host.style.height = '700px'
  document.body.appendChild(host)
  createRoot(host).render(
    <StrictMode>
      <PageVisibleProvider visible>
        <Boundary name="K8sStatesFill"><K8sStates /></Boundary>
      </PageVisibleProvider>
    </StrictMode>,
  )
  await new Promise((r) => setTimeout(r, 600))
  const page = host.firstElementChild
  if (!page) throw new Error('nothing rendered')
  if (page.getBoundingClientRect().height < 600) {
    throw new Error(`the page took ${Math.round(page.getBoundingClientRect().height)}px of a 700px container`)
  }
  // The board is the scrolling surface the cards sit on; it must take what is left over
  // after the toolbar rather than only as much as its content needs.
  for (let i = 0; i < 40 && !host.querySelector('[data-k8s-card]'); i++) await new Promise((r) => setTimeout(r, 100))
  const card = host.querySelector('[data-k8s-card]')
  if (!card) throw new Error('no card was drawn')
  const board = card.closest('.overflow-auto')
  const h = board ? board.getBoundingClientRect().height : 0
  if (h < 300) throw new Error(`the board is ${Math.round(h)}px tall inside a 700px page`)
  // A card opened stands over the board's edge: the board under it keeps its width.
  const w = board.getBoundingClientRect().width
  const pod = host.querySelector('[data-k8s-card][data-tone="warn"]')
  pod.click()
  await new Promise((r) => setTimeout(r, 300))
  if (!host.querySelector('[data-pane$="::why"]')) throw new Error('an amber card did not open on Why')
  if (Math.abs(board.getBoundingClientRect().width - w) > 1) throw new Error('the pane squeezed the board')
  fillDone = true
}
driveBoardFill().catch((err) => record('states board fill', err))

// ---------------------------------------------------------------- a stack, opened
//
// The page-level mounts above stop at the stack list. The editor is where the work is, and it
// went out blank once: an effect read stack.id while the stack was still loading (null), and
// React unmounted the whole tree — no error on screen, just nothing. So open one: a deployed
// stack, whose editor must render its name and say Deploy has nothing to do.
let editorDone = false
async function driveStackEditor() {
  const host = document.createElement('div')
  host.id = 'stack-editor'
  host.style.height = '800px'
  document.body.appendChild(host)
  const auth = { phase: 'authed', user: { id: 1, username: 'owner' }, guest: null,
    refresh: async () => {}, logout: async () => {}, setUser: () => {} }
  createRoot(host).render(
    <StrictMode>
      <ThemeProvider>
        <AuthContext.Provider value={auth}>
          <TerminalProvider>
            <PageVisibleProvider visible>
              <Boundary name="StackEditor"><StackEditor stackId={77} templates={[]} onBack={() => {}} /></Boundary>
            </PageVisibleProvider>
          </TerminalProvider>
        </AuthContext.Provider>
      </ThemeProvider>
    </StrictMode>,
  )
  let text = ''
  for (let i = 0; i < 20; i++) {
    await new Promise((r) => setTimeout(r, 100))
    text = host.textContent || ''
    if (text.includes('Up to date')) break
  }
  if (!text.trim()) throw new Error('the editor rendered nothing — it unmounted on open')
  if (!text.includes('smoke-stack')) throw new Error('the editor did not show the stack it opened')
  if (!text.includes('pg-01')) throw new Error('the canvas did not show the stack\'s nodes')
  if (!text.includes('Up to date')) throw new Error('a deployed stack with nothing to redeploy did not say "Up to date"')
  // Its saved view (0,0) leaves the top row under the toolbar: it opens fitted instead.
  {
    const bar = host.querySelector('[data-tip-avoid].ui-card')
    const pgCard = () => [...host.querySelectorAll('span, div')].find((el) => el.childElementCount === 0 && el.textContent === 'pg-01')
    for (let i = 0; i < 40 && !(bar && pgCard() && pgCard().getBoundingClientRect().top > bar.getBoundingClientRect().bottom); i++) await new Promise((r) => setTimeout(r, 25))
    if (bar && pgCard() && pgCard().getBoundingClientRect().top <= bar.getBoundingClientRect().bottom) throw new Error(`the stack opened with its top row under the toolbar (card ${Math.round(pgCard().getBoundingClientRect().top)}, bar ${Math.round(bar.getBoundingClientRect().bottom)})`)
  }
  // Nothing on the designer comes off into a floating panel.
  const detach = [...host.querySelectorAll('button[title]')].find((b) => /detach|floating panel/i.test(b.title))
  if (detach) throw new Error(`a panel still offers to float: "${detach.title}"`)
  // Activity is a tab of the side panel, in its column; Pin keeps the panel on the node.
  const settle = () => new Promise((r) => setTimeout(r, 80))
  // A card's name: the pointer-down bubbles from it to the card, the way a click on the card does.
  const card = (label) => [...host.querySelectorAll('span, div')].find((el) => el.childElementCount === 0 && el.textContent === label)
  const press = (el) => {
    const r = el.getBoundingClientRect()
    el.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true, button: 0, clientX: r.left + 10, clientY: r.top + 10 }))
    dispatchEvent(new PointerEvent('pointerup', { bubbles: true }))
  }
  // What follows sends page-wide pointer and key events and takes focus; the drives that watch for
  // outside clicks or check where focus goes run at the same time, so this waits for them first.
  for (let i = 0; i < 240 && !(menuDone && finderDone && accountDone && menuTipDone && pickerDone && scratchDone); i++) await new Promise((r) => setTimeout(r, 25))
  // The side panel is there only with a selection; the Intranet's DNS · CA is a badge, not lines.
  if (host.querySelector('[data-side-panel]')) throw new Error('the side panel shows with nothing selected')
  if (!host.textContent.includes('DNS · CA for all 2 nodes')) throw new Error('the Intranet has no "DNS · CA for all N nodes" badge')
  const pg = card('pg-01')
  if (!pg) throw new Error('no pg-01 card to select')
  press(pg)
  await settle()
  if (!host.querySelector('[data-side-panel]')) throw new Error('selecting a node did not open the side panel')
  // The panel opens on the selection itself — its settings, or how it is managed — and the canvas
  // is not faded for that: the fade belongs to the Connections tab, which says so on the canvas.
  const tabNames = [...host.querySelectorAll('[data-side-panel] [role="tab"]')].map((t) => t.textContent)
  if (!['Settings', 'Manage'].includes(tabNames[0])) throw new Error(`the side panel's first tab is ${tabNames[0]}`)
  if (tabNames.at(-1) !== 'Connections') throw new Error(`the side panel's tabs are ${tabNames.join(', ')}`)
  if (host.querySelector('[data-focus-chip]')) throw new Error('the canvas fades for a selection whose Connections tab is not in front')
  // What can be done to the node is a row of named buttons, Delete in words.
  const acts = host.querySelector('[data-side-panel] [data-panel-actions]')
  if (!acts) throw new Error('the side panel has no action row for the selected node')
  if ([...acts.querySelectorAll('button')].some((b) => !b.textContent.trim())) throw new Error('an action in the side panel is an icon with no word')
  ;[...host.querySelectorAll('[data-side-panel] [role="tab"]')].find((t) => t.textContent === 'Connections').click()
  await settle()
  const chip = host.querySelector('[data-focus-chip]')
  if (!chip || !/Showing pg-01's connections/.test(chip.textContent)) throw new Error(`no "Showing pg-01's connections" chip: ${chip?.textContent}`)
  if (!host.querySelector('[data-side-panel] [aria-label="Connections"]')?.textContent.includes('DNS · certificates')) throw new Error('Connections does not list the implied DNS · certificates')
  // (✕ rather than Esc here: a page-wide Escape would close the other drives' menus mid-check.)
  host.querySelector('[aria-label="Close the side panel"]').click()
  await settle()
  if (host.querySelector('[data-side-panel]')) throw new Error('✕ did not close the side panel')
  press(pg)
  await settle()
  const tab = (name) => [...host.querySelectorAll('[role="tab"]')].find((t) => t.textContent === name)
  if (!tab('Activity')) throw new Error('a running PostgreSQL node has no Activity tab in the side panel')
  tab('Activity').click()
  await settle()
  const column = host.querySelector('[data-side-panel]')
  const act = [...host.querySelectorAll('h3')].find((h) => h.textContent === 'Activity')
  if (!act) throw new Error('the Activity tab shows nothing')
  if (!column?.contains(act)) throw new Error('Activity opened outside the side panel')
  const pin = host.querySelector('button[aria-pressed][title*="while you select other nodes"]')
  if (!pin) throw new Error('the side panel has no Pin for the selected node')
  pin.click()
  await settle()
  const intra = card('intranet-01')
  if (intra) {
    press(intra)
    await settle()
    if (!tab('Activity')) throw new Error('pinned to pg-01, the side panel followed the selection away')
  }
  host.querySelector('button[aria-pressed="true"][title^="Pinned to"]')?.click()
  await settle()
  // Files dragged over a running node: it names where a drop goes.
  const dt = new DataTransfer()
  dt.items.add(new File(['x'], 'notes.txt', { type: 'text/plain' }))
  card('pg-01').dispatchEvent(new DragEvent('dragover', { bubbles: true, cancelable: true, dataTransfer: dt }))
  await settle()
  const target = host.querySelector('[data-drop-target]')
  if (!target) throw new Error('dragging a file over a running node shows no drop target')
  if (!/Drop to copy 1 file/.test(target.textContent) || !/pg-01:\/tmp/.test(target.textContent)) throw new Error(`drop target says "${target.textContent}"`)
  dispatchEvent(new DragEvent('dragend', { bubbles: true }))
  await settle()
  if (host.querySelector('[data-drop-target]')) throw new Error('the drop target stayed after the drag ended')
  // The same copy without a drag: "Upload files…" in the node's menu.
  card('pg-01').dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 300, clientY: 300 }))
  await settle()
  const up = [...document.querySelectorAll('[role="menuitem"]')].find((m) => m.textContent.includes('Upload files…'))
  if (!up) throw new Error('a running node\'s menu has no "Upload files…"')
  dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
  await settle()
  // Right-click on empty canvas: the one add-node menu, searchable, a singleton greyed with its reason.
  const canvasEl = host.querySelector('.stk-ambient')?.parentElement
  if (!canvasEl) throw new Error('no canvas to right-click')
  const cr = canvasEl.getBoundingClientRect()
  canvasEl.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: cr.left + 40, clientY: cr.bottom - 40 }))
  await settle()
  const menu = document.querySelector('[data-add-node-menu]')
  if (!menu) throw new Error('right-click on the canvas opened no add-node menu')
  const r0 = menu.getBoundingClientRect()
  if (r0.bottom > innerHeight + 1 || r0.right > innerWidth + 1) throw new Error('the add-node menu runs off the window')
  if (!menu.textContent.includes('Suggested for this stack')) throw new Error('the add-node menu suggests nothing for this stack')
  if (!/1 on the canvas already/.test(menu.textContent)) throw new Error('the placed Intranet is not folded into "1 on the canvas already"')
  const box = menu.querySelector('input')
  if (document.activeElement !== box) throw new Error('the add-node menu does not take typing at once')
  Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(box, 'patroni')
  box.dispatchEvent(new Event('input', { bubbles: true }))
  await settle()
  const opts = [...menu.querySelectorAll('[role="option"]')].map((o) => o.textContent)
  if (!opts.some((t) => t.startsWith('Patroni Cluster') && t.includes('Data › PostgreSQL › Patroni'))) throw new Error(`searching "patroni" shows: ${opts.join(' / ')}`)
  // → on a Data result opens its options: topology, distribution, size, a preview, Add to canvas.
  box.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true }))
  await settle()
  const optsView = document.querySelector('[data-add-options]')
  if (!optsView) throw new Error('→ on a database did not open its options')
  if (!/Patroni/.test(optsView.textContent) || !optsView.querySelector('[data-add-preview]') || !/Add to canvas/.test(optsView.textContent)) throw new Error('the options view is missing its parts')
  // Esc goes back a step (options › Data › home), then closes.
  for (let k = 0; k < 4 && document.querySelector('[data-add-node-menu]'); k++) {
    document.querySelector('[data-add-node-menu]').dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await settle()
  }
  if (document.querySelector('[data-add-node-menu]')) throw new Error('Escape did not close the add-node menu')
  // Validate: the results are in the side panel, and one about a node selects it there.
  const validateBtn = [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Validate')
  if (!validateBtn) throw new Error('no Validate button')
  validateBtn.click()
  await new Promise((r) => setTimeout(r, 300))
  const results = host.querySelector('[data-validation]')
  if (!results) throw new Error('Validate showed no results in the side panel')
  const propsCol = host.querySelector('[data-side-panel]')
  if (!propsCol?.contains(results)) throw new Error('the validation results are not in the side panel')
  const row = [...results.querySelectorAll('button')].find((b) => b.textContent.includes('pg-01 keeps its WAL'))
  if (!row) throw new Error('a result about a node is not a button')
  if ([...results.querySelectorAll('button')].some((b) => b.textContent.includes('The stack has no PMM'))) throw new Error('a stack-wide result pretends to point somewhere')
  host.querySelector('button[aria-pressed="true"][title^="Pinned to"]')?.click()
  intra && press(intra)
  await settle()
  row.click()
  await settle()
  if (!tab('Activity')) throw new Error('clicking a result about pg-01 did not select pg-01')
  if (!host.querySelector('.stk-found')) throw new Error('the node a result is about is not highlighted')
  ;[...results.querySelectorAll('button')].find((b) => b.textContent === 'Dismiss')?.click()
  await settle()
  if (host.querySelector('[data-validation]')) throw new Error('Dismiss left the validation results')
  // Table view: the same toolbar — View and the canvas pill stay; the pill keeps Add and the
  // shortcuts, and drops the zoom and fit that only a canvas has.
  const barBtn = (label) => [...host.querySelectorAll('button')].find((b) => b.textContent.trim().startsWith(label))
  if (!barBtn('Export')) throw new Error('the stack toolbar has no Export')
  barBtn('Table').click()
  await settle()
  if (!barBtn('View')) throw new Error('the Table view lost the View menu')
  const pill = host.querySelector('[role="toolbar"][aria-label="Canvas tools"]')
  if (!pill || pill.offsetParent === null) throw new Error('the Table view lost the canvas tools')
  if (pill.querySelector('[aria-label="Zoom in"]')) throw new Error('zoom is offered in the Table view')
  const addBtn = pill.querySelector('[aria-label="Add a node"]')
  if (!addBtn || addBtn.disabled || !/Add/.test(addBtn.textContent)) throw new Error('Add is not offered, by name, in the Table view')
  // One action is a button, not a menu holding it.
  if (!barBtn('Insert template')) throw new Error('Insert template is not a button of its own')
  barBtn('Canvas').click()
  await settle()
  // The canvas from the keyboard: arrows move the selection between cards, Enter opens its menu.
  const canvasBox = host.querySelector('[aria-roledescription="stack canvas"]')
  if (!canvasBox || canvasBox.tabIndex !== 0) throw new Error('the canvas cannot take focus')
  press(card('pg-01'))
  await settle()
  canvasBox.focus()
  const key = (k) => canvasBox.dispatchEvent(new KeyboardEvent('keydown', { key: k, bubbles: true, cancelable: true }))
  key('ArrowLeft'); await settle()
  const said = () => canvasBox.querySelector('[aria-live]')?.textContent || ''
  const leftOf = said()
  key('ArrowRight'); await settle()
  if (!/^pg-01,/.test(said())) throw new Error(`ArrowRight did not come back to pg-01 (hears "${said()}", before "${leftOf}")`)
  if (/^pg-01,/.test(leftOf)) throw new Error('ArrowLeft did not move off pg-01')
  key('Enter'); await settle()
  if (![...document.querySelectorAll('[role="menuitem"]')].length) throw new Error('Enter opened no menu')
  dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
  await settle()
  // Dragging a card places it by hand in its own lane: a pin shows, and "Tidy layout" in the
  // canvas tools puts it back; Undo brings the hand-placed order back.
  {
    const cardEl = () => [...host.querySelectorAll('.stk-node')].find((el) => el.textContent.includes('pg-01'))
    const pinned = () => !!cardEl()?.querySelector('[aria-label="Placed by hand"]')
    const r = cardEl().getBoundingClientRect()
    const id = { pointerId: 61, isPrimary: false }
    cardEl().dispatchEvent(new PointerEvent('pointerdown', { ...id, bubbles: true, button: 0, clientX: r.left + 30, clientY: r.top + 12 }))
    dispatchEvent(new PointerEvent('pointermove', { ...id, bubbles: true, clientX: r.left + 31, clientY: r.top + 13 }))
    await settle()
    if (pinned()) throw new Error('a one-pixel jitter placed the card by hand')
    dispatchEvent(new PointerEvent('pointermove', { ...id, bubbles: true, clientX: r.left + 400, clientY: r.top + 90 }))
    await settle()
    const lane = () => [...host.querySelectorAll('span')].find((el) => el.textContent === 'Data')?.parentElement?.getBoundingClientRect()
    dispatchEvent(new PointerEvent('pointerup', { ...id, bubbles: true, clientX: r.left + 400, clientY: r.top + 90 }))
    await new Promise((res) => setTimeout(res, 400))
    if (!pinned()) throw new Error('a dragged card shows no pin')
    if (getSelection()?.toString()) throw new Error(`dragging a card left text selected: "${getSelection().toString().slice(0, 40)}"`)
    if (document.body.style.userSelect) throw new Error('text selection stayed off after the drop')
    const c = cardEl().getBoundingClientRect(), l = lane()
    if (l && (c.left < l.left - 1 || c.right > l.right + 1)) throw new Error(`the card left its lane: card ${Math.round(c.left)}-${Math.round(c.right)}, lane ${Math.round(l.left)}-${Math.round(l.right)}`)
    const tidy = host.querySelector('[data-tidy-layout]')
    if (!tidy) throw new Error('no "Tidy layout" in the canvas tools while a card is placed by hand')
    tidy.click()
    await new Promise((res) => setTimeout(res, 400))
    if (pinned() || host.querySelector('[data-tidy-layout]')) throw new Error('Tidy layout left the card placed by hand')
    dispatchEvent(new KeyboardEvent('keydown', { key: 'z', ctrlKey: true, metaKey: true, bubbles: true }))
    await new Promise((res) => setTimeout(res, 400))
    if (!pinned()) throw new Error('Undo did not bring back the hand-placed card')
  }
  for (const u of unnamedIn(host, 'StackEditor')) record('unnamed control', new Error(u))
  for (const u of unlabelledIn(host, 'StackEditor')) record('unlabelled field', new Error(u))
  editorDone = true
}
driveStackEditor().catch((err) => record('stack editor', err))


// ---------------------------------------------------------------- the Scratchboard, driven
//
// Right-click to add, the text area growing with its text, close and undo, an arrow drawn by
// dragging from one card onto another, collapse, and search — all of it pointer events and
// measured heights, which only a real browser has.
let scratchDone = false
async function driveScratchboard() {
  const host = document.createElement('div')
  // On screen, over the other pages: elementFromPoint (how a dropped arrow finds its card)
  // sees only what is in the viewport. Offset and transformed like a page in its tab wrapper
  // (the fade-in leaves a transform), so the menus have to place themselves by the window.
  host.style.cssText = 'position:fixed;left:120px;top:60px;width:1280px;height:740px;z-index:9999;background:#fff;transform:translateY(0)'
  document.body.appendChild(host)
  createRoot(host).render(
    <StrictMode>
      <PageVisibleProvider visible>
        <Boundary name="ScratchboardDriven"><Scratchboard /></Boundary>
      </PageVisibleProvider>
    </StrictMode>,
  )
  const tick = (ms = 40) => new Promise((r) => setTimeout(r, ms))
  const btn = (pred) => [...host.querySelectorAll('button')].find(pred)
  const cards = () => [...host.querySelectorAll('[data-card-id]')]
  await tick(200)
  const board = host.querySelector('[data-board].relative')
  if (!board) throw new Error('no board')
  const r = board.getBoundingClientRect()

  // Right-click the board: the card menu opens at the pointer, and the card picked lands there.
  board.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: r.left + 200, clientY: r.top + 150 }))
  const findNote = () => [...document.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Quick Note' && !host.contains(b))
  // Polled: with every page mounted beside it the menu can take more than one short tick.
  for (let i = 0; i < 25 && !findNote(); i++) await tick()
  const note = findNote()
  if (!note) throw new Error('right-click opened no card menu')
  // At the pointer, moved in only as far as it takes to stay in the window.
  const mr = note.closest('.grid').getBoundingClientRect()
  const want = { x: Math.max(8, Math.min(r.left + 200, innerWidth - 500)), y: Math.max(8, Math.min(r.top + 150, innerHeight - 440)) }
  if (Math.abs(mr.left - want.x) > 2 || Math.abs(mr.top - want.y) > 2) {
    throw new Error(`the card menu opened at ${Math.round(mr.left)}, ${Math.round(mr.top)}, not at ${Math.round(want.x)}, ${Math.round(want.y)}`)
  }
  note.click()
  await tick()
  if (cards().length !== 1) throw new Error(`expected 1 card, have ${cards().length}`)
  const c1 = cards()[0]
  if (Math.abs(parseFloat(c1.style.left) - 200) > 1 || Math.abs(parseFloat(c1.style.top) - 150) > 1) {
    throw new Error(`the card landed at ${c1.style.left}, ${c1.style.top}, not where the board was right-clicked`)
  }

  // The text area grows with its text, up to a ceiling, then scrolls.
  const ta = c1.querySelector('textarea')
  const type = (v) => {
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value').set.call(ta, v)
    ta.dispatchEvent(new Event('input', { bubbles: true }))
  }
  const h0 = ta.getBoundingClientRect().height
  type(Array.from({ length: 20 }, (_, i) => `hello line ${i}`).join('\n'))
  await tick()
  const h1 = ta.getBoundingClientRect().height
  if (h1 < h0 * 1.8) throw new Error(`20 lines left the text area at ${Math.round(h1)}px (was ${Math.round(h0)}px)`)
  if (ta.scrollHeight > ta.clientHeight + 2) throw new Error('20 lines still scroll inside the text area')
  type(Array.from({ length: 200 }, (_, i) => `line ${i}`).join('\n'))
  await tick()
  if (ta.getBoundingClientRect().height > h1 * 2 || ta.style.overflowY !== 'auto') throw new Error('200 lines must stop growing at the ceiling and scroll')

  // Close, then Undo brings it back with its text.
  btn((b) => (b.title || '').startsWith('Close'))?.click()
  await tick()
  if (cards().length !== 0) throw new Error('close left the card')
  btn((b) => b.textContent.trim() === 'Undo')?.click()
  await tick()
  if (cards().length !== 1 || !cards()[0].querySelector('textarea')?.value.startsWith('line 0')) throw new Error('Undo did not bring the card back as it was')

  // A second card, and an arrow dragged from the first onto it.
  btn((b) => b.textContent.trim() === 'Add card')?.click()
  await tick()
  btn((b) => b.textContent.trim() === 'Checklist')?.click()
  await tick()
  if (cards().length !== 2) throw new Error('Add card did not add the second card')
  const [a, b] = cards()
  const handle = a.querySelector('[title^="Drag onto"]')
  const hr = handle.getBoundingClientRect()
  const br = b.querySelector('.cursor-move').getBoundingClientRect()
  handle.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true, cancelable: true, button: 0, clientX: hr.left + 3, clientY: hr.top + 3 }))
  window.dispatchEvent(new PointerEvent('pointermove', { clientX: br.left + 40, clientY: br.top + 8 }))
  await tick()
  window.dispatchEvent(new PointerEvent('pointerup', { clientX: br.left + 40, clientY: br.top + 8 }))
  await tick()
  const arrows = host.querySelectorAll('path[marker-end]')
  if (arrows.length !== 1) {
    const at = document.elementFromPoint(br.left + 40, br.top + 8)
    throw new Error(`dragging onto the second card drew ${arrows.length} arrows (handle ${Math.round(hr.left)},${Math.round(hr.top)}; target ${Math.round(br.left)},${Math.round(br.top)}; under it: ${at?.tagName}.${at?.className} in card ${at?.closest?.('[data-card-id]')?.dataset.cardId}; b=${b.dataset.cardId}; viewport ${innerWidth}x${innerHeight})`)
  }

  // Collapse hides the body; search finds the card and rings it.
  btn((b) => b.title === 'Collapse to the title bar')?.click()
  await tick()
  if (cards()[0].querySelector('textarea')) throw new Error('a collapsed card still shows its body')
  const search = host.querySelector('input[placeholder="Search every board"]')
  Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(search, 'line 199')
  search.dispatchEvent(new Event('input', { bubbles: true }))
  await tick()
  const hit = btn((b) => b.textContent.includes('Board 1 ›'))
  if (!hit) throw new Error('search found nothing')
  hit.click()
  await tick()
  if (!cards()[0].className.includes('ring-2') || !cards()[0].querySelector('textarea')) throw new Error('a search hit must open and ring its card')

  // Every kind of card opens from the menu and survives its effects, on a board of its own.
  btn((b) => b.title === 'New board')?.click()
  await tick()
  btn((b) => b.textContent.trim() === 'Add card')?.click()
  await tick()
  const kinds = [...host.querySelectorAll('.grid.grid-cols-3 button')].map((b) => b.textContent.trim())
  if (kinds.length < 20) throw new Error(`the card menu lists ${kinds.length} kinds`)
  for (const k of kinds) {
    if (!host.querySelector('.grid.grid-cols-3')) { btn((b) => b.textContent.trim() === 'Add card').click(); await tick(10) }
    btn((b) => b.textContent.trim() === k && b.closest('.grid.grid-cols-3'))?.click()
    await tick(15)
  }
  if (cards().length !== kinds.length) throw new Error(`opened ${cards().length} of ${kinds.length} kinds of card`)
  scratchDone = true
}
const scratchRun = driveScratchboard().catch((err) => record('scratchboard', err))

// Fit: a stack wider than the canvas at 100% opens with every lane box on screen, ~32 px clear of
// every edge, below the toolbar and above the minimap's band — zoomed out to get there — and
// "Fit stack" gives the same.
let fitDone = false
async function driveFit() {
  for (const width of [1100, 1300, 1440]) await fitAt(width)
  fitDone = true
}
async function fitAt(width) {
  const host = document.createElement('div')
  host.style.cssText = `position:fixed;left:0;top:0;width:${width}px;height:760px;visibility:hidden`
  document.body.appendChild(host)
  const auth = { phase: 'authed', user: { id: 1, username: 'owner' }, guest: null, refresh: async () => {}, logout: async () => {}, setUser: () => {} }
  createRoot(host).render(
    <ThemeProvider><AuthContext.Provider value={auth}><TerminalProvider><PageVisibleProvider visible>
      <Boundary name="StackEditor fit"><StackEditor stackId={78} templates={[]} onBack={() => {}} /></Boundary>
    </PageVisibleProvider></TerminalProvider></AuthContext.Provider></ThemeProvider>,
  )
  const boxes = () => [...host.querySelectorAll('[data-lane-box]')]
  for (let i = 0; i < 60 && boxes().length < 4; i++) await new Promise((r) => setTimeout(r, 50))
  await new Promise((r) => setTimeout(r, 600))
  const check = (when) => {
    const wrap = host.querySelector('[aria-roledescription="stack canvas"]')?.getBoundingClientRect()
    const bar = host.querySelector('[data-tip-avoid].ui-card')?.getBoundingClientRect()
    if (!wrap || !bar) throw new Error(`${when}: no canvas or toolbar`)
    const ls = boxes().map((b) => b.getBoundingClientRect())
    if (ls.length < 4) throw new Error(`${when}: ${ls.length} lane boxes`)
    // The docked library covers the canvas's left: a fitted stack starts right of it.
    const lib = host.querySelector('[data-library]')?.getBoundingClientRect()
    if (!lib) throw new Error(`${when}: no docked library, the default`)
    const spill = [...host.querySelectorAll('[data-library] button')].filter((b) => b.scrollWidth > b.clientWidth + 1)
    if (spill.length) throw new Error(`${when}: library text runs out of its button: ${spill.map((b) => b.textContent).join(', ')}`)
    const left = Math.min(...ls.map((r) => r.left)) - lib.right, right = wrap.right - Math.max(...ls.map((r) => r.right))
    const top = Math.min(...ls.map((r) => r.top)) - bar.bottom, bottom = wrap.bottom - Math.max(...ls.map((r) => r.bottom))
    const z = host.querySelector('[role="toolbar"][aria-label="Canvas tools"]')?.textContent.match(/(\d+)%/)?.[1]
    if (left < 28 || right < 28 || top < 28 || bottom < 28) throw new Error(`${when}: lane boxes not clear of the edges (left ${Math.round(left)}, right ${Math.round(right)}, below the toolbar ${Math.round(top)}, bottom ${Math.round(bottom)}) at ${z}%`)
    // The 1100 px canvas is narrower than this stack at 100%: it has to zoom out.
    if (/^1100 /.test(when) && !(Number(z) < 100)) throw new Error(`${when}: a stack wider than the canvas did not zoom out (${z}%)`)
  }
  // Looked at until it holds, three seconds at most: the fit is made when the canvas knows its size.
  const holds = async (when) => {
    for (let i = 0; ; i++) {
      try { check(when); return } catch (e) { if (i >= 60) throw e }
      await new Promise((r) => setTimeout(r, 50))
    }
  }
  await holds(`${width} px, on open`)
  const fitBtn = host.querySelector('[aria-label="Fit stack"]')
  fitBtn.click()
  await new Promise((r) => setTimeout(r, 300))
  await holds(`${width} px, after Fit stack`)
  host.remove()
}
driveFit().catch((err) => record('fit', err))

// The cores table (re-test PG/Valkey): a systemd-coredump name of 90 characters does not push the
// table into a horizontal scroll in the page's width at a 1024 px window (about 930 px), nor at 1280.
let coresWidthDone = false
async function driveCoresWidth() {
  const long = { ...FIX_CORES.cores[0], id: 'fx:sdc', name: 'core.postgres.26.4c1d5e0f8a9b4c2d9e7f6a5b4c3d2e1f.20451.1797915180000000', how: 'abort',
    verdict: { class: 'hang-abort', line: 'Hung, then aborted: 3 wait behind pid 20381 holder, which holds AccessShareLock on qr_lab.t and is idle in transaction.' } }
  for (const width of [930, 1184]) {
    const host = document.createElement('div')
    host.style.cssText = `position:fixed;left:0;top:0;width:${width}px;visibility:hidden`
    document.body.appendChild(host)
    const root = createRoot(host)
    root.render(<Boundary name="cores width"><CoresHome data={{ cores: [long, ...FIX_CORES.cores], nodes: [] }} api={FIXTURE_API} onOpen={() => {}} onRefresh={() => {}} /></Boundary>)
    for (let i = 0; i < 40 && !host.querySelector('table'); i++) await new Promise((r) => setTimeout(r, 50))
    const box = host.querySelector('table')?.parentElement
    if (!box) throw new Error(`${width} px: no cores table`)
    if (box.scrollWidth > box.clientWidth + 1) throw new Error(`${width} px: the cores table scrolls (${box.scrollWidth} > ${box.clientWidth} px)`)
    root.unmount(); host.remove()
  }
  coresWidthDone = true
}
driveCoresWidth().catch((err) => record('cores width', err))

// The icon rail: a group (Data tools) opens its menu beside the rail with the first page focused,
// the arrow keys move through it, a pick opens that page and closes the menu, and Escape closes
// it and gives focus back to the rail button. Diagnose is one workspace: its button opens it.
// A statement from another tool, on the mounted Explorer: it opens in a tab that asks for a server,
// takes the one picked, and nothing is run.
let inboundDone = false
async function driveInbound() {
  const page = document.getElementById('page-DatabaseExplorer')
  const until = async (what, fn) => {
    for (let i = 0; i < 200; i++) { const v = fn(); if (v) return v; await new Promise((r) => setTimeout(r, 25)) }
    throw new Error(`${what}: ${page.textContent.slice(0, 300)}`)
  }
  // It changes the address, which closes an open menu: the menus' own checks go first.
  for (let i = 0; i < 280 && !(menuDone && finderDone && accountDone && menuTipDone && pickerDone); i++) await new Promise((r) => setTimeout(r, 25))
  let ran = 0
  const was = window.fetch
  window.fetch = (u, o) => { if (/dbexplorer\/(query|sessions)$/.test(String(u))) ran += 1; return was(u, o) }
  await until('the connections', () => page.textContent.includes('PostgreSQL'))
  openInExplorer(evidenceTab({ from: 'Stalk Summary', engine: 'postgres', text: 'SELECT $1 FROM inbound_t', name: 'gone-01', title: 'Session 7' }))
  const pick = await until('the choice of a server', () => [...page.querySelectorAll('[role="note"] select')][0])
  if (!page.textContent.includes('gone-01 is not among the running servers.')) throw new Error('it does not say the server is gone')
  if ([...pick.options].some((o) => o.value === dbxPMM.id)) throw new Error("PMM's own database is offered")
  Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value').set.call(pick, dbxConnection.id)
  pick.dispatchEvent(new Event('change', { bubbles: true }))
  await until('the tab on the server picked', () => !page.querySelector('[role="note"] select') && page.textContent.includes('From Stalk Summary') && page.textContent.includes('No session yet'))
  if (!page.textContent.includes('inbound_t')) throw new Error('the text is not in the editor')
  // A write typed in the editor gets its line, and the page is still there after it (what runs on a
  // change of the text is only run in a browser).
  const box = await until('the editor', () => [...page.querySelectorAll('textarea')].find((e) => e.value.includes('inbound_t')))
  Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value').set.call(box, 'UPDATE inbound_t SET a = 1 WHERE id = 2')
  box.dispatchEvent(new Event('input', { bubbles: true }))
  await until('the line about a write', () => page.textContent.includes('Try it in a transaction'))
  if (ran) throw new Error('something was run')
  window.fetch = was
  inboundDone = true
}
driveInbound().catch((e) => record('inbound statement', e))

let finderDone = false
async function driveRailMenu() {
  const host = document.createElement('div')
  document.body.appendChild(host)
  const opened = []
  createRoot(host).render(<StrictMode><IconRail nav={NAV} active="stack-designer" onOpen={(id) => opened.push(id)} /></StrictMode>)
  const diag = () => host.querySelector('button[aria-label="Diagnose"]')
  for (let i = 0; i < 100 && !diag(); i++) await new Promise((r) => setTimeout(r, 20))
  diag().click()
  if (opened[0] !== 'log-summary') throw new Error(`Diagnose opened ${opened[0]}, want its workspace (log-summary)`)
  if (document.querySelector('[role="menu"][aria-label="Diagnose"]')) throw new Error('Diagnose opened a menu')
  opened.length = 0
  const btn = () => host.querySelector('button[aria-label="Data tools"]')
  const menu = () => document.querySelector('[role="menu"][aria-label="Data tools"]')
  const wait = async (ok) => { for (let i = 0; i < 100 && !ok(); i++) await new Promise((r) => setTimeout(r, 20)) }
  btn().click()
  await wait(() => menu() && document.activeElement?.getAttribute('role') === 'menuitem')
  if (!menu()) throw new Error('the Diagnose menu did not open')
  const items = [...menu().querySelectorAll('[role="menuitem"]')]
  if (document.activeElement !== items[0]) throw new Error(`focus is on ${document.activeElement?.textContent}, not the first page`)
  menu().dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true }))
  if (document.activeElement !== items[1]) throw new Error('ArrowDown did not move to the next page')
  items[1].click()
  await wait(() => !menu())
  if (menu()) throw new Error('picking a page left the menu open')
  if (opened[0] !== 'queryrun') throw new Error(`opened ${opened[0]}, want queryrun`)
  btn().click()
  await wait(() => menu())
  dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
  await wait(() => !menu())
  if (menu()) throw new Error('Escape did not close the menu')
  if (document.activeElement !== btn()) throw new Error('Escape did not give focus back to the rail')
  host.remove()
  finderDone = true
}
// After the Scratchboard check: this one presses Escape on the window, which closes any open
// menu — the Scratchboard's card menu too, when the two overlapped.
// The checks that move focus or press keys on the window run one after another: side by side,
// one's Escape or focus closes another's menu or tooltip.
scratchRun.finally(() => driveRailMenu().catch((err) => record('rail menu', err)))
  .then(() => menuTipRun()).then(() => pickerRun())

// The account menu: the avatar opens it, and Light / Dark / System are in it and apply at once.
let accountDone = false
async function driveAccountMenu() {
  const host = document.createElement('div')
  document.body.appendChild(host)
  createRoot(host).render(
    <ThemeProvider>
      <SettingsCtx.Provider value={{ settings: { theme: 'dark' }, save: async () => {}, system: {}, saveSystem: async () => {}, loaded: true }}>
        <AccountMenu user={{ username: 'testuser01', firstName: 'Test', lastName: 'User' }} onLogout={() => {}} onProfile={() => {}} />
      </SettingsCtx.Provider>
    </ThemeProvider>,
  )
  const wait = async (ok) => { for (let i = 0; i < 100 && !ok(); i++) await new Promise((r) => setTimeout(r, 20)) }
  const avatar = () => host.querySelector('button[aria-label^="Account"]')
  await wait(avatar)
  avatar().click()
  const group = () => host.querySelector('[role="group"][aria-label="Theme"]')
  await wait(group)
  if (!group()) throw new Error('the account menu has no theme choice')
  const labels = [...group().querySelectorAll('button')].map((b) => b.textContent)
  if (labels.join() !== 'System,Light,Dark') throw new Error(`theme buttons: ${labels.join()}`)
  group().querySelectorAll('button')[1].click()
  await wait(() => document.documentElement.dataset.theme === 'light')
  if (document.documentElement.dataset.theme !== 'light') throw new Error('picking Light did not apply it')
  host.remove()
  accountDone = true
}
driveAccountMenu().catch((err) => record('account menu', err))

// The dock: a surface shows only where it was opened (its page, and on Stacks its stack), its
// content stays mounted while hidden — an iframe in it loads once, not on every return — the
// top bar's list has it everywhere, and closing it closes it.
let dockDone = false
async function driveDock() {
  // A tooltip from the page does not draw over a window: the tooltip drives go first, so these
  // windows are not over the bubbles they check.
  await new Promise((r) => setTimeout(r, 0)) // the drives declared further down exist by then
  for (let i = 0; i < 200 && !(menuTipDone && tipsDone); i++) await new Promise((r) => setTimeout(r, 25))
  const host = document.createElement('div')
  host.style.cssText = 'position:fixed;left:0;top:0;width:1000px;height:700px;display:flex;flex-direction:column'
  document.body.appendChild(host)
  // Presses stay in here: other drives running alongside close their menus on a press elsewhere.
  host.addEventListener('pointerdown', (e) => e.stopPropagation())
  let loads = 0
  window.__dockLoad = () => { loads++ }
  let api = null
  const Grab = () => { api = useDock(); return null }
  function Surfaces({ open }) {
    return (
      <>
        {open.includes('t') && <DockPanel id="term:a" title="ps-01 · root" status="connected" stackId={6} onClose={() => {}} onFocus={() => host.querySelector('[data-probe="term-input"]')?.focus()}><div data-probe="term">shell<input aria-label="shell input" data-probe="term-input" /></div></DockPanel>}
        {open.includes('t2') && <DockPanel id="term:b" title="ps-02 · root" status="connected" stackId={6} onClose={() => {}}><div data-probe="term2">shell 2</div></DockPanel>}
        {open.includes('w') && (
          <DockPanel id="browser:w" title="PMM" stackId={6} onClose={() => {}} header={<span data-probe="toolbar">address</span>}>
            <iframe title="probe" srcDoc="<p>page</p>" onLoad={() => window.__dockLoad()} />
          </DockPanel>
        )}
        {open.includes('many') && ['c', 'd', 'e', 'f'].map((k) => <DockPanel key={k} id={`term:${k}`} title={`node-${k} · root`} tab={`node-${k}`} status="connected" stackId={6} onClose={() => {}}><div>shell {k}</div></DockPanel>)}
        {open.includes('f') && <DockPanel id="files:6:n1" title="Files · ps-01" stackId={6} onClose={() => {}}><div data-probe="files">files</div></DockPanel>}
      </>
    )
  }
  const root = createRoot(host)
  const draw = (open) => root.render(
    <DockProvider><Grab /><DockMenu labelOf={(p) => `Stacks / #${p.stackId}`} /><div style={{ position: 'relative', flex: 1 }}><DockArea /></div><Surfaces open={open} /></DockProvider>,
  )
  const wait = async (ok) => { for (let i = 0; i < 100 && !ok(); i++) await new Promise((r) => setTimeout(r, 20)) }
  const settle = () => new Promise((r) => setTimeout(r, 60))
  draw([])
  await wait(() => api)
  api.setScope({ page: 'stack-designer', stackId: 6 })
  draw(['t', 't2', 'w', 'f'])
  const wins = () => [...host.querySelectorAll('[data-window]')]
  const winOf = (kind) => host.querySelector(`[data-window="${kind}"]`)
  await wait(() => wins().length === 3 && loads === 1)
  // Two consoles share one window; the web page and the file manager have their own.
  if (wins().length !== 3) throw new Error(`windows: ${wins().map((w) => w.dataset.window).join(', ')}`)
  if (winOf('term').querySelectorAll('[role="tab"]').length !== 2) throw new Error('the second console did not join the terminal window')
  if (loads !== 1) throw new Error(`the iframe loaded ${loads} times on opening`)
  const layer = host.querySelector('[data-window-layer]').getBoundingClientRect()
  const fr = winOf('files').getBoundingClientRect()
  if (fr.width < layer.width * 0.6 || fr.height < layer.height * 0.6) throw new Error(`the file manager opened small: ${Math.round(fr.width)}×${Math.round(fr.height)} of ${Math.round(layer.width)}×${Math.round(layer.height)}`)
  const wr = winOf('web').getBoundingClientRect()
  if (wr.width < layer.width * 0.85) throw new Error('a web page did not open at about 90% of the page')
  const shown = (probe) => { const el = host.querySelector(`[data-probe="${probe}"]`); return !!el && el.offsetParent !== null }
  if (!shown('toolbar')) throw new Error('the web window shows no toolbar')
  // Somewhere else: the terminal window comes along, the others hide, nothing is unmounted,
  // the list still has them all.
  api.setScope({ page: 'benchmark', stackId: null })
  await wait(() => wins().length === 1)
  if (wins().length !== 1 || !winOf('term')) throw new Error(`on another page: ${wins().map((w) => w.dataset.window).join(', ') || 'no windows'}, want only the terminal window`)
  const listBtn = () => host.querySelector('button[aria-label^="Open windows"]')
  // It counts windows (two consoles share one), not tabs.
  if (!listBtn() || !/: 3$/.test(listBtn().getAttribute('aria-label'))) throw new Error(`the top bar list counts ${listBtn()?.getAttribute('aria-label')}, want 3 windows`)
  api.setScope({ page: 'stack-designer', stackId: 6 })
  await wait(() => wins().length === 3)
  await new Promise((r) => setTimeout(r, 120))
  if (loads !== 1) throw new Error(`the iframe reloaded on return (${loads} loads)`)
  // Split: both consoles side by side, each half the window.
  const splitBtn = () => [...winOf('term').querySelectorAll('button')].find((b) => b.textContent.trim() === 'Split')
  // What follows presses, drags, sends keys page-wide and checks where focus goes; the drives that
  // close a menu on a press elsewhere, or take focus (the stack editor), run at the same time, so
  // this waits for them first.
  for (let i = 0; i < 280 && !(menuDone && finderDone && accountDone && menuTipDone && pickerDone && editorDone); i++) await new Promise((r) => setTimeout(r, 25))
  splitBtn().click()
  await wait(() => shown('term') && shown('term2'))
  const a = host.querySelector('[data-dock-body="term:a"]').getBoundingClientRect()
  const b = host.querySelector('[data-dock-body="term:b"]').getBoundingClientRect()
  if (!shown('term') || !shown('term2') || Math.abs(a.width - b.width) > 2 || (a.right > b.left + 1 && b.right > a.left + 1)) throw new Error(`split does not show both consoles side by side: ${shown('term')} ${shown('term2')} ${Math.round(a.left)}-${Math.round(a.right)} ${Math.round(b.left)}-${Math.round(b.right)}`)
  // …in the strip's order (ps-01's tab is first, though ps-02 is the active one), each under its
  // tab's name, the pane with the keyboard marked; a press in the other pane moves the mark.
  if (a.left > b.left) throw new Error('split shows the second tab on the left')
  const labels = () => [...winOf('term').querySelectorAll('[data-pane-label]')]
  if (labels().map((l) => l.textContent.trim()).join('|') !== 'ps-01 · root|ps-02 · root') throw new Error(`split pane names: ${labels().map((l) => l.textContent).join('|')}`)
  const marked = () => labels().find((l) => l.getAttribute('aria-current') === 'true')?.textContent.trim()
  if (marked() !== 'ps-02 · root') throw new Error(`the pane with the keyboard is not marked: ${marked()}`)
  host.querySelector('[data-dock-body="term:a"]').dispatchEvent(new PointerEvent('pointerdown', { pointerId: 45, isPrimary: false, bubbles: true, button: 0 }))
  await wait(() => marked() === 'ps-01 · root')
  if (marked() !== 'ps-01 · root') throw new Error('a press in the left pane did not give it the mark')
  if (host.querySelector('[data-dock-body="term:a"]').getBoundingClientRect().left > host.querySelector('[data-dock-body="term:b"]').getBoundingClientRect().left) throw new Error('choosing a pane swapped the panes')
  // Terminals are dark in either theme; a file manager follows the page.
  if (winOf('term').dataset.theme !== 'dark' || host.querySelector('[data-dock-body="term:a"]').dataset.theme !== 'dark') throw new Error('a terminal window is not dark')
  if (winOf('files').dataset.theme || host.querySelector('[data-window-layer]').dataset.theme || host.querySelector('[data-dock-body="files:6:n1"]').dataset.theme) throw new Error('the file manager window is dark whatever the theme')
  splitBtn().click()
  await settle()
  // A tab dragged out of its window becomes a window of its own…
  const tabOf = (title) => [...host.querySelectorAll('[role="tab"]')].find((t) => t.textContent.includes(title))
  const drag = async (el, to) => {
    const r = el.getBoundingClientRect()
    // A pointer of its own: other drives send window-wide pointer events at the same time.
    const id = { pointerId: 41, isPrimary: false }
    el.dispatchEvent(new PointerEvent('pointerdown', { ...id, bubbles: true, button: 0, clientX: r.left + 20, clientY: r.top + 10 }))
    await settle()
    dispatchEvent(new PointerEvent('pointermove', { ...id, bubbles: true, clientX: r.left + 30, clientY: r.top + 20 }))
    await settle()
    dispatchEvent(new PointerEvent('pointermove', { ...id, bubbles: true, clientX: to.x, clientY: to.y }))
    await settle()
    dispatchEvent(new PointerEvent('pointerup', { ...id, bubbles: true, clientX: to.x, clientY: to.y }))
    await settle()
  }
  const tw = winOf('term').getBoundingClientRect()
  await drag(tabOf('ps-02'), { x: Math.min(layer.right - 40, tw.right + 60), y: Math.max(layer.top + 20, tw.top - 60) })
  await wait(() => host.querySelectorAll('[data-window="term"]').length === 2)
  if (host.querySelectorAll('[data-window="term"]').length !== 2) throw new Error(`a tab dragged out did not become a window of its own: ${wins().map((w) => w.dataset.window + ':' + w.querySelectorAll('[role="tab"]').length).join(' ')} tw=${Math.round(tw.left)},${Math.round(tw.top)},${Math.round(tw.right)},${Math.round(tw.bottom)} layer=${Math.round(layer.top)}`)
  // …and dropped on another window's tab strip, merges into it.
  const first = [...host.querySelectorAll('[data-window="term"]')].find((w) => w.textContent.includes('ps-01'))
  const fs = first.getBoundingClientRect()
  await drag(tabOf('ps-02'), { x: fs.left + fs.width / 2, y: fs.top + 20 })
  await wait(() => host.querySelectorAll('[data-window="term"]').length === 1)
  if (host.querySelectorAll('[data-window="term"]').length !== 1 || winOf('term').querySelectorAll('[role="tab"]').length !== 2) throw new Error('dropping a tab on a tab strip did not merge it')
  const order = () => [...winOf('term').querySelectorAll('[role="tab"]')].map((t) => t.textContent.match(/ps-0\d/)[0]).join(',')
  if (order() !== 'ps-01,ps-02') throw new Error(`dropped past the last tab, it did not land last: ${order()}`)
  // A click on a tab chooses it: the press alone puts no sheet over the strip to swallow it.
  const selected = (title) => tabOf(title).getAttribute('aria-selected') === 'true'
  {
    const r = tabOf('ps-01 · root').getBoundingClientRect()
    const id = { pointerId: 42, isPrimary: false }
    tabOf('ps-01 · root').dispatchEvent(new PointerEvent('pointerdown', { ...id, bubbles: true, button: 0, clientX: r.left + 12, clientY: r.top + 8 }))
    await settle()
    if (host.querySelector('[data-window-layer] > .z-\\[9998\\]')) throw new Error('pressing a tab put the drag sheet over it')
    dispatchEvent(new PointerEvent('pointerup', { ...id, bubbles: true, clientX: r.left + 13, clientY: r.top + 8 }))
    await wait(() => selected('ps-01 · root'))
    if (!selected('ps-01 · root') || selected('ps-02')) throw new Error('clicking an older tab did not choose it')
  }
  // Dragged along its own strip, a tab moves: ps-02 to before ps-01, with a marker on the way.
  {
    const t = tabOf('ps-02'); const r = t.getBoundingClientRect(); const to = tabOf('ps-01 · root').getBoundingClientRect()
    const id = { pointerId: 43, isPrimary: false }
    t.dispatchEvent(new PointerEvent('pointerdown', { ...id, bubbles: true, button: 0, clientX: r.left + 20, clientY: r.top + 10 }))
    await settle()
    dispatchEvent(new PointerEvent('pointermove', { ...id, bubbles: true, clientX: to.left + 4, clientY: to.top + 10 }))
    await settle()
    if (!host.querySelector('[data-drop-marker]')) throw new Error('no insertion marker while dragging a tab along its strip')
    dispatchEvent(new PointerEvent('pointerup', { ...id, bubbles: true, clientX: to.left + 4, clientY: to.top + 10 }))
    await wait(() => order() === 'ps-02,ps-01')
    if (order() !== 'ps-02,ps-01') throw new Error(`dragging a tab along its strip did not reorder it: ${order()}`)
    if (host.querySelectorAll('[data-window="term"]').length !== 1) throw new Error('reordering a tab tore it out')
  }
  // Ctrl+PgDn from a tab moves to the next one.
  tabOf('ps-02').dispatchEvent(new KeyboardEvent('keydown', { key: 'PageDown', ctrlKey: true, bubbles: true }))
  await wait(() => selected('ps-01 · root') && !selected('ps-02'))
  if (!selected('ps-01 · root')) throw new Error('Ctrl+PgDn did not move to the next tab')
  // Torn out and dropped before the first tab of the other window, it lands first.
  {
    const tw2 = winOf('term').getBoundingClientRect()
    await drag(tabOf('ps-01 · root'), { x: Math.min(layer.right - 40, tw2.right + 60), y: Math.max(layer.top + 20, tw2.top - 60) })
    await wait(() => host.querySelectorAll('[data-window="term"]').length === 2)
    // Side by side, so neither covers the other's strip.
    for (const w of api.wins.filter((x) => x.kind === 'term')) api.patchWin(w.id, { mode: w.tabs.includes('term:a') ? 'right' : 'left' })
    await settle()
    const lead = tabOf('ps-02').getBoundingClientRect()
    await drag(tabOf('ps-01 · root'), { x: lead.left + 3, y: lead.top + lead.height / 2 })
    await wait(() => host.querySelectorAll('[data-window="term"]').length === 1)
    if (order() !== 'ps-01,ps-02') throw new Error(`a tab merged at the front of a strip did not land first: ${order()} wins=${JSON.stringify(api.wins.map((w) => [w.mode, w.tabs]))} lead=${Math.round(lead.left)},${Math.round(lead.top)}`)
  }
  // Minimise: gone from the page, in the list as minimised, back from it.
  winOf('web').querySelector('[aria-label="Minimise to the windows list"]').click()
  await wait(() => !winOf('web'))
  if (winOf('web') || shown('toolbar')) throw new Error('minimising left the web window on the page')
  listBtn().click()
  await settle()
  const item = [...host.querySelectorAll('[role="menuitem"]')].find((m) => m.textContent.includes('PMM'))
  if (!item || !/minimised/.test(item.textContent)) throw new Error('the list does not say the web window is minimised')
  item.click()
  await wait(() => winOf('web'))
  if (!winOf('web')) throw new Error('picking it from the list did not bring it back')
  // The terminal window minimised: a pill at the bottom ("ps-01 +1"), one row with its two tabs under
  // it in the list, and a click on the pill brings it back.
  winOf('term').querySelector('[aria-label="Minimise to the windows list"]').click()
  await wait(() => !winOf('term') && host.querySelector('[data-min-pill]'))
  const pill = host.querySelector('[data-min-pill]')
  if (!pill || !/\+1/.test(pill.textContent)) throw new Error(`no pill for the minimised terminal window: ${pill?.textContent}`)
  const layerBox = host.querySelector('[data-window-layer]').getBoundingClientRect()
  if (pill.getBoundingClientRect().bottom < layerBox.bottom - 40) throw new Error('the pill is not at the bottom of the page')
  listBtn().click()
  await settle()
  const grp = host.querySelector('[role="menu"][aria-label="Open windows"] [role="group"]')
  if (!grp || !/Terminals · 2 tabs/.test(grp.textContent) || !/minimised/.test(grp.textContent) || grp.querySelectorAll('[role="menuitem"]').length !== 3) throw new Error(`the list does not group the window's tabs: ${grp?.textContent}`)
  listBtn().click()
  await settle()
  // Other drives running alongside may take focus afterwards: what counts is that the terminal got it.
  let gotFocus = false
  host.querySelector('[data-probe="term-input"]').addEventListener('focus', () => { gotFocus = true }, { once: true })
  pill.click()
  await wait(() => winOf('term'))
  if (!winOf('term') || host.querySelector('[data-min-pill]')) throw new Error('clicking the pill did not restore the window')
  await wait(() => gotFocus)
  if (!gotFocus) throw new Error('restoring did not focus the terminal')
  // Resize from the left edge: the left side moves, the right stays.
  {
    const tw = api.wins.find((w) => w.kind === 'term')
    api.patchWin(tw.id, { mode: 'free', rect: { x: 0.3, y: 0.3, w: 0.4, h: 0.5 } })
    await settle()
    const before = winOf('term').getBoundingClientRect()
    const edge = host.querySelector(`[data-resize="l"]`)
    const handles = () => [...host.querySelectorAll('[data-resize]')]
    if (handles().length < 8) throw new Error(`resize handles: ${handles().length}`)
    // The left edge of the terminal window: the handle straddling its left side.
    const lh = handles().find((h) => h.dataset.resize === 'l' && Math.abs(h.getBoundingClientRect().left + 5 - before.left) < 2)
    if (!lh || !edge) throw new Error('no left-edge handle on the terminal window')
    const id = { pointerId: 46, isPrimary: false }
    const lr = lh.getBoundingClientRect()
    lh.dispatchEvent(new PointerEvent('pointerdown', { ...id, bubbles: true, button: 0, clientX: lr.left + 5, clientY: lr.top + 40 }))
    await settle()
    dispatchEvent(new PointerEvent('pointermove', { ...id, bubbles: true, clientX: lr.left - 95, clientY: lr.top + 40 }))
    await settle()
    dispatchEvent(new PointerEvent('pointerup', { ...id, bubbles: true, clientX: lr.left - 95, clientY: lr.top + 40 }))
    await settle()
    const after = winOf('term').getBoundingClientRect()
    if (Math.abs(after.left - (before.left - 100)) > 3 || Math.abs(after.right - before.right) > 2) throw new Error(`left-edge resize: ${Math.round(before.left)}-${Math.round(before.right)} → ${Math.round(after.left)}-${Math.round(after.right)}`)
    // Snapped halves: dragging the edge they share resizes both.
    const fw = api.wins.find((w) => w.kind === 'files')
    api.patchWin(tw.id, { mode: 'left' })
    api.patchWin(fw.id, { mode: 'right', min: false })
    await settle()
    const L0 = winOf('term').getBoundingClientRect()
    const sh = handles().find((h) => h.dataset.resize === 'r' && Math.abs(h.getBoundingClientRect().left + 5 - L0.right) < 2)
    if (!sh) throw new Error('a snapped left half offers no shared edge')
    const sr = sh.getBoundingClientRect()
    const id2 = { pointerId: 47, isPrimary: false }
    sh.dispatchEvent(new PointerEvent('pointerdown', { ...id2, bubbles: true, button: 0, clientX: sr.left + 5, clientY: sr.top + 60 }))
    await settle()
    dispatchEvent(new PointerEvent('pointermove', { ...id2, bubbles: true, clientX: sr.left + 85, clientY: sr.top + 60 }))
    await settle()
    dispatchEvent(new PointerEvent('pointerup', { ...id2, bubbles: true, clientX: sr.left + 85, clientY: sr.top + 60 }))
    await settle()
    const L1 = winOf('term').getBoundingClientRect(), R1 = winOf('files').getBoundingClientRect()
    if (Math.abs(L1.right - (L0.right + 80)) > 3 || Math.abs(R1.left - L1.right) > 2) throw new Error(`shared edge: left ${Math.round(L0.right)} → ${Math.round(L1.right)}, right starts ${Math.round(R1.left)}`)
    if (api.wins.find((w) => w.id === tw.id).mode !== 'left') throw new Error('moving the shared edge unsnapped the window')
    // Double-click on the strip's empty space: fill the page, and back.
    const strip = winOf('term').querySelector('[role="tablist"]').parentElement.parentElement
    strip.dispatchEvent(new MouseEvent('dblclick', { bubbles: true }))
    await settle()
    if (api.wins.find((w) => w.id === tw.id).mode !== 'full') throw new Error('double-clicking the strip did not fill the page')
    api.setSplit({ x: 0.5, y: 0.5 })
    api.patchWin(tw.id, { mode: 'free' })
    api.patchWin(fw.id, { mode: 'free' })
    await settle()
  }
  await new Promise((r) => setTimeout(r, 120))
  if (loads !== 1) throw new Error(`moving windows around reloaded the iframe (${loads} loads)`)
  // Another stack: not its windows, except the terminal window, which shows everywhere.
  api.setScope({ page: 'stack-designer', stackId: 7 })
  await wait(() => wins().length === 1)
  if (wins().length !== 1 || !winOf('term')) throw new Error('stack 6\'s file manager or web window shows on stack 7')
  // Six consoles in a narrow window: tabs that fit, the newest (active) among them, the rest under
  // "N more", and no scrollbar under the strip.
  api.setScope({ page: 'stack-designer', stackId: 6 })
  draw(['t', 't2', 'w', 'f', 'many'])
  await wait(() => winOf('term')?.querySelectorAll('[role="tab"]').length >= 1 && api.wins.find((w) => w.kind === 'term')?.tabs.length === 6)
  {
    const tw = api.wins.find((w) => w.kind === 'term')
    api.patchWin(tw.id, { mode: 'free', rect: { x: 0.05, y: 0.3, w: 0.47, h: 0.5 } })
    await wait(() => winOf('term').querySelector('[data-more-tabs]'))
    const strip = winOf('term').querySelector('[role="tablist"]')
    const more = winOf('term').querySelector('[data-more-tabs]')
    const seen = [...strip.querySelectorAll('[role="tab"]')]
    if (!more || seen.length >= 6) throw new Error(`six tabs in a narrow window: ${seen.length} shown, more=${!!more}`)
    if (!/\d more/.test(more.textContent) || Number(more.textContent.match(/\d+/)[0]) + seen.length !== 6) throw new Error(`"${more.textContent}" with ${seen.length} shown`)
    if (!seen.some((t) => t.textContent.includes('node-f'))) throw new Error('the newest (active) tab is not in view')
    if (strip.scrollWidth > strip.clientWidth + 1) throw new Error(`the tab strip scrolls: ${strip.scrollWidth} > ${strip.clientWidth} px, ${seen.length} tabs of ${seen.map((t) => t.getBoundingClientRect().width.toFixed(1)).join('/')} px, "N more" ${more.getBoundingClientRect().width.toFixed(1)} px, strip box ${strip.parentElement.clientWidth} px`)
    more.click()
    await wait(() => document.querySelectorAll('[role="menu"][aria-label="All tabs"] [role="menuitem"]').length === 6)
    const item = [...document.querySelectorAll('[role="menu"][aria-label="All tabs"] [role="menuitem"]')].find((m) => m.textContent.includes('ps-01'))
    if (!item) throw new Error('"N more" does not list every tab')
    // Drawn above the terminal's own content, not under it: a click where the row is lands on it.
    const ir = item.getBoundingClientRect()
    // (Other drives' pages share this document: only the window layer counts as covering it.)
    const hit = document.elementsFromPoint(ir.left + ir.width / 2, ir.top + ir.height / 2).find((el) => item.contains(el) || host.contains(el))
    if (!hit || !item.contains(hit)) throw new Error(`the "N more" menu is covered by ${hit?.outerHTML?.slice(0, 80)}`)
    item.click()
    await wait(() => [...strip.querySelectorAll('[role="tab"]')].some((t) => t.textContent.includes('ps-01') && t.getAttribute('aria-selected') === 'true'))
    if (![...winOf('term').querySelectorAll('[role="tab"]')].some((t) => t.textContent.includes('ps-01') && t.getAttribute('aria-selected') === 'true')) throw new Error('a tab chosen from "N more" did not come into view')
  }
  // "Close all" on a window of several tabs asks first, Cancel focused; Cancel keeps them all.
  {
    const tw = api.wins.find((w) => w.kind === 'term')
    const n = tw.tabs.length
    winOf('term').querySelector(`[aria-label^="Close all ${n} tabs"]`).click()
    await wait(() => document.querySelector('[role="alertdialog"]'))
    const dlg = document.querySelector('[role="alertdialog"]')
    if (!dlg || !new RegExp(`Close ${n} terminal sessions`).test(dlg.textContent) || !/ps-01/.test(dlg.textContent)) throw new Error(`no confirmation naming the sessions: ${dlg?.textContent}`)
    if (document.activeElement?.textContent.trim() !== 'Cancel') throw new Error(`Cancel is not focused: ${document.activeElement?.textContent}`)
    document.activeElement.click()
    await wait(() => !document.querySelector('[role="alertdialog"]'))
    if (api.wins.find((w) => w.kind === 'term')?.tabs.length !== n) throw new Error('Cancel closed tabs')
  }
  // Closing one (the owner unmounts it): its tab and its holder go.
  api.setScope({ page: 'stack-designer', stackId: 6 })
  draw(['t', 't2', 'f'])
  await wait(() => !host.querySelector('[data-dock-body="browser:w"]') && wins().length === 2)
  if (winOf('web') || host.querySelector('[data-dock-body="browser:w"]')) throw new Error(`a closed surface left its window or its holder: win=${!!winOf('web')} holder=${!!host.querySelector('[data-dock-body="browser:w"]')} wins=${JSON.stringify(api.wins.map((w) => w.tabs))}`)
  root.unmount()
  host.remove()
  dockDone = true
}
driveDock().catch((err) => record('dock', err))

// No tooltip opens inside an open menu; the same one outside a menu still does.
let menuTipDone = false
async function driveMenuTooltip() {
  const host = document.createElement('div')
  document.body.appendChild(host)
  createRoot(host).render(
    <div>
      <div role="menu"><Hint text="inside a menu"><button type="button" data-probe="in">In</button></Hint></div>
      <Hint text="outside a menu"><button type="button" data-probe="out">Out</button></Hint>
    </div>,
  )
  const wait = (ms) => new Promise((r) => setTimeout(r, ms))
  const btn = (p) => host.querySelector(`[data-probe="${p}"]`)
  for (let i = 0; i < 50 && !btn('in'); i++) await wait(20)
  btn('in').focus()
  await wait(60)
  if ([...document.querySelectorAll('[role="tooltip"]')].some((t) => t.textContent.includes('inside a menu'))) throw new Error('a tooltip opened inside a menu')
  // Retried: the other checks still mounting pages scroll and press, and any of those closes an
  // open tooltip — the rule this check is not about.
  const outOpen = () => [...document.querySelectorAll('[role="tooltip"]')].some((t) => t.textContent.includes('outside a menu'))
  for (let i = 0; i < 8 && !outOpen(); i++) {
    btn('out').blur()
    btn('out').focus()
    await wait(40)
  }
  if (![...document.querySelectorAll('[role="tooltip"]')].some((t) => t.textContent.includes('outside a menu'))) throw new Error('the tooltip outside a menu did not open')
  btn('out').blur()
  host.remove()
  menuTipDone = true
}
const menuTipRun = () => driveMenuTooltip().catch((err) => record('menu tooltip', err))

// The target picker by keyboard: open it, type to narrow, arrow to an option, Enter picks it.
// And the shared target: what is picked in one tool is where another tool's picker starts.
let pickerDone = false
async function driveTargetPicker() {
  const host = document.createElement('div')
  document.body.appendChild(host)
  let picked = null
  const targets = [
    { key: 'a', stackId: 7, stackName: 'lab', kind: 'node', node: { id: 'pg-01', label: 'pg-01' }, engine: 'postgres' },
    { key: 'b', stackId: 7, stackName: 'lab', kind: 'node', node: { id: 'ps-01', label: 'ps-01' }, engine: 'mysql' },
    { key: 'c', stackId: 7, stackName: 'lab', kind: 'node', node: { id: 'ps-02', label: 'ps-02' }, engine: 'mysql' },
  ]
  setSharedTarget(null)
  createRoot(host).render(<TargetPicker targets={targets} value={null} onChange={(t) => { picked = t }} label="Target" />)
  const wait = async (ok) => { for (let i = 0; i < 100 && !ok(); i++) await new Promise((r) => setTimeout(r, 20)) }
  const btn = () => host.querySelector('button[aria-haspopup="listbox"]')
  await wait(btn)
  btn().click()
  const search = () => host.querySelector('input[aria-label="Find a target"]')
  await wait(() => search() && document.activeElement === search())
  if (document.activeElement !== search()) throw new Error('the search box did not take focus')
  const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set
  setter.call(search(), 'ps')
  search().dispatchEvent(new Event('input', { bubbles: true }))
  await wait(() => host.querySelectorAll('[role="option"]').length === 2)
  if (host.querySelectorAll('[role="option"]').length !== 2) throw new Error('typing "ps" did not narrow to the two MySQL nodes')
  search().dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true }))
  search().dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }))
  await wait(() => picked)
  if (picked?.key !== 'c') throw new Error(`Enter after one ArrowDown picked ${picked?.key}, want c`)
  if (host.querySelector('[role="listbox"]')) throw new Error('the list stayed open after a pick')
  const shared = getSharedTarget()
  if (shared?.stackId !== 7 || shared?.nodeId !== 'ps-02') throw new Error(`picking ps-02 did not share it: ${JSON.stringify(shared)}`)
  host.remove()

  // Inside a Field (a <label>), a click still opens the list and a pick still closes it: a
  // label replays a click on its first control, which would toggle the list straight back.
  const hostL = document.createElement('div')
  document.body.appendChild(hostL)
  let inLabel = null
  createRoot(hostL).render(<Field label="Server"><TargetPicker targets={targets} value={null} adopt={false} onChange={(t) => { inLabel = t }} label="Server" /></Field>)
  await wait(() => hostL.querySelector('button[aria-haspopup="listbox"]'))
  hostL.querySelector('button[aria-haspopup="listbox"] span').click()
  await wait(() => hostL.querySelector('[role="listbox"]'))
  if (!hostL.querySelector('[role="listbox"]')) throw new Error('inside a Field, a click on the picker did not leave its list open')
  hostL.querySelectorAll('[role="option"]')[0].click()
  await wait(() => inLabel && !hostL.querySelector('[role="listbox"]'))
  if (inLabel?.key !== 'a' || hostL.querySelector('[role="listbox"]')) throw new Error('inside a Field, a pick did not choose and close')
  hostL.remove()
  setSharedTarget({ stackId: 7, nodeId: 'ps-02' })

  // Another tool's picker, with nothing chosen, starts on ps-02 — under its own key for it.
  const host2 = document.createElement('div')
  document.body.appendChild(host2)
  let adopted = null
  let refused = null
  const other = targets.map((t) => ({ ...t, key: `bench:${t.key}` }))
  createRoot(host2).render(<>
    <TargetPicker targets={other} value={null} onChange={(t) => { adopted = t }} label="Server" />
    <TargetPicker targets={other} value={null} onChange={(t) => { refused = t }} label="Client" adopt={false} />
  </>)
  await wait(() => adopted)
  if (adopted?.key !== 'bench:c') throw new Error(`another tool did not start on the shared node: ${adopted?.key}`)
  if (refused) throw new Error('a picker with adopt off took the shared node')
  // A node the tool cannot use is not taken, even when it is the shared one.
  let third = null
  const host3 = document.createElement('div')
  document.body.appendChild(host3)
  createRoot(host3).render(<TargetPicker targets={other.map((t) => (t.key === 'bench:c' ? { ...t, disabled: true, reason: 'not here' } : t))}
    value={null} onChange={(t) => { third = t }} label="Node" />)
  await new Promise((r) => setTimeout(r, 120))
  if (third) throw new Error('a disabled shared node was taken')
  host2.remove()
  host3.remove()

  // multiple (Log Summary): ticks add and the list stays open, a node from another stack starts a
  // new selection (oneStack), a stack's All takes its nodes, and one node alone is the shared node.
  setSharedTarget(null)
  const many = [
    ...targets,
    { key: 'z', stackId: 8, stackName: 'other', kind: 'node', node: { id: 'pg-09', label: 'pg-09' }, engine: 'postgres' },
  ]
  let keys = []
  function Many() {
    const [v, setV] = useState([])
    return <TargetPicker multiple oneStack targets={many} value={v} label="Nodes" onChange={(list) => { keys = list.map((t) => t.key); setV(keys) }} />
  }
  const host4 = document.createElement('div')
  document.body.appendChild(host4)
  createRoot(host4).render(<Field label="Nodes"><Many /></Field>)
  const btn4 = () => host4.querySelector('button[aria-haspopup="listbox"]')
  await wait(btn4)
  btn4().click()
  const opt = (k) => [...host4.querySelectorAll('[role="option"]')].find((o) => o.textContent.includes(k))
  await wait(() => opt('ps-01'))
  if (host4.querySelector('[role="listbox"]')?.getAttribute('aria-multiselectable') !== 'true') throw new Error('the list does not say it takes several')
  opt('ps-01').click()
  await wait(() => keys.length === 1)
  if (getSharedTarget()?.nodeId !== 'ps-01') throw new Error('one node ticked alone did not become the shared node')
  opt('ps-02').click()
  await wait(() => keys.length === 2)
  if (keys.join() !== 'b,c' || !host4.querySelector('[role="listbox"]')) throw new Error(`two ticks: ${keys}, list open ${!!host4.querySelector('[role="listbox"]')}`)
  if (!/lab › ps-01, ps-02/.test(btn4().textContent)) throw new Error(`the button reads ${btn4().textContent}`)
  if (getSharedTarget()?.nodeId !== 'ps-01') throw new Error('two nodes changed the shared node')
  opt('pg-09').click()
  await wait(() => keys.join() === 'z')
  if (keys.join() !== 'z') throw new Error(`a node on another stack mixed in: ${keys}`)
  const all = [...host4.querySelectorAll('[role="group"]')].find((g) => g.getAttribute('aria-label') === 'lab')?.querySelector('button')
  all.click()
  await wait(() => keys.length === 3)
  if (keys.slice().sort().join() !== 'a,b,c') throw new Error(`All on lab took ${keys}`)
  host4.remove()

  setSharedTarget(null)
  pickerDone = true
}
const pickerRun = () => driveTargetPicker().catch((err) => record('target picker', err))

// A node panel's tabs on one row: what does not fit goes under More, which names the open tab when
// it is one of those. And a VNC desktop's own control bar, hidden inside the dock.
let tabsDone = false
async function drivePanelTabs() {
  const host = document.createElement('div')
  host.style.cssText = 'position:fixed;left:0;top:0;width:260px'
  document.body.appendChild(host)
  const tabs = ['Overview', 'Credentials', 'Users', 'Replication', 'Backup', 'TLS', 'Directory login', 'Encryption'].map((label, i) => ({ id: `t${i}`, label }))
  let value = 't0'
  const root = createRoot(host)
  const draw = () => root.render(<PanelTabs tabs={tabs} value={value} onChange={(v) => { value = v; draw() }} />)
  draw()
  const wait = async (ok) => { for (let i = 0; i < 100 && !ok(); i++) await new Promise((r) => setTimeout(r, 20)) }
  const row = () => host.querySelector('[role="tablist"]')
  await wait(() => row() && row().querySelectorAll('[role="tab"]').length < tabs.length)
  const shown = row().querySelectorAll('[role="tab"]').length
  if (shown >= tabs.length) throw new Error('eight tabs in 260px all stayed on the row')
  if (row().scrollHeight > 40) throw new Error(`the tab row wrapped (${row().scrollHeight}px tall)`)
  const more = [...row().querySelectorAll('button')].find((b) => b.getAttribute('aria-haspopup') === 'menu')
  if (!more) throw new Error('no More button for the tabs that did not fit')
  more.click()
  await wait(() => host.querySelector('[role="menu"]'))
  const enc = [...host.querySelectorAll('[role="menuitemradio"]')].find((b) => b.textContent === 'Encryption')
  if (!enc) throw new Error('the last tab is not under More')
  enc.click()
  await wait(() => value === 't7' && !host.querySelector('[role="menu"]'))
  if (value !== 't7') throw new Error('picking under More did not open that tab')
  const moreNow = [...row().querySelectorAll('button')].find((b) => b.getAttribute('aria-haspopup') === 'menu')
  if (!moreNow?.textContent.startsWith('Encryption')) throw new Error(`More does not name the open tab: "${moreNow?.textContent}"`)
  root.unmount()
  host.remove()

  const doc = document.implementation.createHTMLDocument('noVNC')
  doc.body.innerHTML = '<div id="noVNC_control_bar_anchor">bar</div><canvas></canvas>'
  hideNoVNCBar(doc)
  hideNoVNCBar(doc)
  if (doc.querySelectorAll('#dbcanvas-hide-novnc-bar').length !== 1) throw new Error('the noVNC bar style was not added exactly once')
  tabsDone = true
}
drivePanelTabs().catch((err) => record('panel tabs', err))

// The Packets reading views, driven: measure on the Ladder (shift-click, Esc, Shift+↓), the
// to-scale axis, a flight recorder's hit selected in the Ladder, and the Map's playback.
let pktDone = false
async function drivePacketViews() {
  const host = document.createElement('div')
  // Fixed and scrolling on its own, so revealing a row never scrolls the page under the other drives.
  host.style.cssText = 'position:fixed;left:0;top:0;width:1100px;height:600px;overflow:auto;z-index:-1'
  document.body.appendChild(host)
  const cap = { ...pktViewsFx.capture, id: 'lab' }
  let setFocus = null
  let setV = null
  function Mount() {
    const [view, setView] = useState('ladder')
    const [focus, setF] = useState(null)
    const [chain, setChain] = useState(null)
    setFocus = setF
    setV = setView
    return <PktReadingViews cap={cap} view={view} setView={setView} table={<p>TABLE</p>} onPickFrame={() => {}}
      chainId={chain} onOpenChain={setChain} onCloseChain={() => setChain(null)} focusFrame={focus} />
  }
  const root = createRoot(host)
  root.render(<Mount />)
  const wait = async (ok) => { for (let i = 0; i < 150 && !ok(); i++) await new Promise((r) => setTimeout(r, 20)) }
  const rows = () => [...host.querySelectorAll('[data-prow]')]
  const click = (el, shift) => el.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, shiftKey: !!shift }))
  const key = (el, k, shift) => el.dispatchEvent(new KeyboardEvent('keydown', { key: k, bubbles: true, cancelable: true, shiftKey: !!shift }))
  const bar = () => host.querySelector('[data-pmeasure]')
  try {
    await wait(() => rows().length > 10)
    if (rows().length <= 10) throw new Error('the Ladder never drew its rows')
    const dns = rows().find((b) => b.getAttribute('aria-label')?.includes('DNS A, AAAA'))
    const bind = rows().find((b) => b.getAttribute('aria-label')?.includes('LDAP bind cn=admin'))
    click(dns)
    click(bind, true)
    await wait(() => bar())
    if (!bar()?.textContent.includes('Δ 603.')) throw new Error(`shift-click did not measure: ${bar()?.textContent}`)
    const live = bar().closest('[aria-live]')
    if (!live) throw new Error('the measure is not in a live region')
    bind.focus()
    key(bind, 'Escape')
    await wait(() => !bar())
    if (bar()) throw new Error('Esc did not clear the measure')
    key(bind, 'ArrowDown', true)
    await wait(() => bar()?.textContent.includes('Δ'))
    if (!bar()?.textContent.includes('Δ')) throw new Error('Shift+↓ did not measure')
    if (document.activeElement === bind || !document.activeElement?.dataset?.prow) throw new Error('Shift+↓ did not move the focus to the next row')
    key(document.activeElement, 'Escape')
    await wait(() => !bar())

    const scale = [...host.querySelectorAll('button')].find((b) => b.textContent === 'to scale')
    click(scale)
    await wait(() => host.querySelector('[data-pgap="break"]'))
    if (!host.querySelector('[data-pgap="break"]')) throw new Error('to scale drew no cut gap')
    if (rows().length !== pktViewsFx.ladderOpen.rows.length) throw new Error('to scale lost rows')
    click([...host.querySelectorAll('button')].find((b) => b.textContent === 'rows'))
    await wait(() => !host.querySelector('[data-pgap]'))

    const b = pktViewsFx.ladderOpen.rows.find((r) => r.label.startsWith('LDAP bind cn=admin'))
    setFocus({ capId: 'lab', frame: 26, ts: b.t, n: 1 })
    const hit = () => rows().find((x) => x.getAttribute('aria-label')?.includes('LDAP bind cn=admin') && x.getAttribute('aria-pressed') === 'true')
    await wait(() => hit() && document.activeElement === hit())
    if (!hit()) throw new Error('the hit did not select its row in the Ladder')
    if (document.activeElement !== hit()) throw new Error('the hit row did not get the focus')

    setV('map')
    const play = () => [...host.querySelectorAll('[data-pplay] button')].find((x) => /Play|Pause/.test(x.textContent))
    await wait(() => play())
    if (!play()) throw new Error('the Map has no Play')
    click(play())
    await wait(() => /Playing at 1×: \d\.\d*[1-9]/.test(host.querySelector('[data-pstatus]')?.textContent || ''))
    const st = host.querySelector('[data-pstatus]')?.textContent || ''
    if (!/^Playing at 1×: \d\.\d*[1-9]/.test(st)) throw new Error(`playback did not move: ${st}`)
    const fast = [...host.querySelectorAll('[data-pplay] button')].find((x) => x.textContent === '100×')
    click(fast)
    await wait(() => fast.getAttribute('aria-pressed') === 'true')
    if (fast.getAttribute('aria-pressed') !== 'true') throw new Error('the speed did not switch to 100×')
    if (play()?.textContent.includes('Pause')) click(play())
    const said = () => host.querySelector('[data-pplay] [aria-live]')?.textContent || ''
    await wait(() => /^(Paused|Played to the end)/.test(said()))
    if (!/^(Paused|Played to the end)/.test(said())) throw new Error(`pausing was not announced: ${said()}`)
    click([...host.querySelectorAll('[data-pplay] button')].find((x) => x.getAttribute('aria-label') === 'Step to the next moment with traffic'))
    await wait(() => (host.querySelector('[data-pplay] [aria-live]')?.textContent || '').startsWith('Stepped'))
    if (!host.querySelector('[data-pedge="active"], [data-pedge="error"]')) throw new Error('stepping lit no edge')
  } finally {
    root.unmount()
    host.remove()
    pktDone = true
  }
}
drivePacketViews().catch((err) => record('packet views', err))

// The Operator debugger's shell against a session that answers: levels, a stop, its clock and the
// ways to leave it, who drives, a lost socket. It moves the focus, so it waits for the drives that
// look at theirs.
let opdDone = false
;(async () => {
  for (let i = 0; i < 280 && !(menuDone && finderDone && accountDone && menuTipDone && pickerDone && tipsDone && scratchDone); i++) await new Promise((r) => setTimeout(r, 25))
  await driveOpDebugger()
  opdDone = true
})().catch((e) => record('operator debugger', e))

// The stack's Passwords panel. It presses Escape on the page, which closes any menu another drive
// has open, and opens the editor drive's stack: it runs after them.
let passwordsDone = false
;(async () => {
  for (let i = 0; i < 400 && !(editorDone && dockDone && opdDone); i++) await new Promise((r) => setTimeout(r, 25))
  await driveStackPasswords()
  passwordsDone = true
})().catch((e) => record('passwords panel', e))

// Single pages (pages-drive.jsx), each laid over the page for a moment: after everything else.
let pagesDone = false
;(async () => {
  for (let i = 0; i < 480 && !passwordsDone; i++) await new Promise((r) => setTimeout(r, 25))
  await drivePages()
  pagesDone = true
})().catch((e) => record('page drives', e))

// Give effects, their microtasks and the stubbed fetches a turn, then report: once every
// driven check has finished, or at 17 s (inside browser.mjs's 20 s virtual-time budget). A
// fixed 2.5 s report cut short a check whose timers ran late on a busy machine, and 8 s became
// too tight once the drives grew (the dock drive alone is a long chain of waits).
const allDone = () => inboundDone && fitDone && menuDone && tipsDone && editorDone && scratchDone && fillDone && finderDone && accountDone && dockDone && menuTipDone && pickerDone && tabsDone && pktDone && opdDone && passwordsDone && pagesDone
const reportAt = (t) => setTimeout(() => (allDone() || t >= 17000 ? report() : reportAt(t + 250)), t === 2500 ? 2500 : 250)
reportAt(2500)
// unnamed lists the buttons and links on the mounted pages that a screen reader would announce
// as just "button": no text, no aria-label or aria-labelledby, no title.
function unnamedIn(root, name) {
  const out = []
  for (const el of root.querySelectorAll('button, a[href], [role="button"], [role="menuitem"], [role="tab"]')) {
    const text = (el.textContent || '').replace(/\s+/g, '')
    const label = el.getAttribute('aria-label') || el.getAttribute('aria-labelledby') || el.getAttribute('title')
    if (!text && !label) out.push(`${name}: <${el.tagName.toLowerCase()} class="${(el.getAttribute('class') || '').slice(0, 60)}">${el.innerHTML.slice(0, 80)}`)
  }
  return out
}
// unlabelled lists the form fields with no name of their own: no <label> (wrapping or for=),
// no aria-label or aria-labelledby, no title. A placeholder does not count — it goes as soon as
// something is typed.
function unlabelledIn(root, name) {
  const out = []
  for (const el of root.querySelectorAll('input:not([type="hidden"]):not([type="file"]), select, textarea')) {
    const by = el.id && root.ownerDocument.querySelector(`label[for="${CSS.escape(el.id)}"]`)
    if (el.closest('label') || by || el.getAttribute('aria-label') || el.getAttribute('aria-labelledby') || el.getAttribute('title')) continue
    out.push(`${name}: <${el.tagName.toLowerCase()} type="${el.getAttribute('type') || ''}" placeholder="${el.getAttribute('placeholder') || ''}" class="${(el.getAttribute('class') || '').slice(0, 50)}">`)
  }
  return out
}
function unnamed() {
  return PAGES.flatMap(([name]) => {
    const page = document.getElementById(`page-${name}`)
    return page ? unnamedIn(page, name) : []
  })
}
function report() {
  for (const u of unnamed()) record('unnamed control', new Error(u))
  for (const [name] of PAGES) {
    const page = document.getElementById(`page-${name}`)
    if (page) for (const u of unlabelledIn(page, name)) record('unlabelled field', new Error(u))
  }
  const blank = PAGES.filter(([name]) => (document.getElementById(`page-${name}`)?.textContent || '').trim() === '')
    .map(([name]) => name)
  const out = document.createElement('pre')
  out.id = 'result'
  if (!menuDone && !failures.some((f) => f.startsWith('pod console menu'))) {
    record('pod console menu', new Error('never finished — did a submenu stop opening?'))
  }
  if (!tipsDone && !failures.some((f) => f.startsWith('tooltip switch'))) {
    record('tooltip switch', new Error('never finished — did the hover stop opening a bubble?'))
  }
  if (!editorDone && !failures.some((f) => f.startsWith('stack editor'))) {
    record('stack editor', new Error('never finished — did the editor stop rendering?'))
  }
  if (!scratchDone && !failures.some((f) => f.startsWith('scratchboard'))) {
    record('scratchboard', new Error('never finished'))
  }
  if (!fillDone && !failures.some((f) => f.startsWith('states board fill'))) {
    record('states board fill', new Error('never finished — did the page stop rendering?'))
  }
  if (!pickerDone && !failures.some((f) => f.startsWith('target picker'))) {
    record('target picker', new Error('never finished'))
  }
  if (!menuTipDone && !failures.some((f) => f.startsWith('menu tooltip'))) {
    record('menu tooltip', new Error('never finished'))
  }
  if (!fitDone && !failures.some((f) => f.startsWith('fit'))) {
    record('fit', new Error('never finished'))
  }
  if (!dockDone && !failures.some((f) => f.startsWith('dock'))) {
    record('dock', new Error('never finished'))
  }
  if (!accountDone && !failures.some((f) => f.startsWith('account menu'))) {
    record('account menu', new Error('never finished'))
  }
  if (!pktDone && !failures.some((f) => f.startsWith('packet views'))) {
    record('packet views', new Error('never finished'))
  }
  if (!coresWidthDone && !failures.some((f) => f.startsWith('cores width'))) {
    record('cores width', new Error('never finished'))
  }
  if (!inboundDone && !failures.some((f) => f.startsWith('inbound statement'))) {
    record('inbound statement', new Error('never finished'))
  }
  if (!opdDone && !failures.some((f) => f.startsWith('operator debugger'))) {
    record('operator debugger', new Error('never finished'))
  }
  if (!passwordsDone && !failures.some((f) => f.startsWith('passwords panel'))) {
    record('passwords panel', new Error('never finished'))
  }
  if (!pagesDone && !failures.some((f) => f.startsWith('page drives'))) {
    record('page drives', new Error('never finished'))
  }
  if (!finderDone && !failures.some((f) => f.startsWith('rail menu'))) {
    record('rail menu', new Error('never finished'))
  }
  if (failures.length === 0 && blank.length === 0) {
    out.textContent = 'ALL PAGES MOUNTED'
    document.title = 'OK'
  } else {
    out.textContent = [
      ...(blank.length ? [`BLANK: ${blank.join(', ')}`] : []),
      ...failures,
    ].join('\n\n')
    document.title = `FAIL(${blank.length + failures.length})`
  }
  document.body.appendChild(out)
}
