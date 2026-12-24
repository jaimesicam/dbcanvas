// The stack's Passwords panel, driven in a real browser: masked until asked for, folded accounts
// the search still finds, Show all ending by itself, a cluster that loads and fails on its own,
// a guest's masked list, and its place beside the toolbar at narrow widths.
import { createRoot } from 'react-dom/client'
import { StrictMode } from 'react'
import { ThemeProvider } from '../src/theme/ThemeProvider.jsx'
import { TerminalProvider } from '../src/terminal/TerminalProvider.jsx'
import { AuthContext } from '../src/auth/AuthProvider.jsx'
import { PageVisibleProvider } from '../src/lib/usePolling.jsx'
import { SECRET_MASK } from '../src/lib/stackPasswords.js'
import StackPasswords from '../src/components/StackPasswords.jsx'
import { StackEditor } from '../src/pages/StackDesigner.jsx'
import { passwordGroups, clusterGroups, everestGroups } from './stack-passwords-data.js'

const nap = (ms) => new Promise((r) => setTimeout(r, ms))
const until = async (what, fn) => {
  for (let i = 0; i < 120; i++) { const v = fn(); if (v) return v; await nap(25) }
  throw new Error(`never saw ${what}`)
}
const need = (ok, what) => { if (!ok) throw new Error(what) }
const SAMPLE = /sample-[a-z0-9]/
const type = (el, v) => { Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(el, v); el.dispatchEvent(new Event('input', { bubbles: true })) }

// What this file's stack ids answer; everything else is the harness's.
const maskedGroups = passwordGroups.slice(0, 2).map((g) => ({ ...g, accounts: g.accounts.map((a) => ({ ...a, password: SECRET_MASK })) }))
let offTries = 0
let reads = 0
let letCluster = null
const clusterGate = new Promise((r) => { letCluster = r })
function answer(url) {
  const m = /\/api\/stacks\/(\d+)\/passwords(?:\/clusters\/(.+))?$/.exec(url)
  if (!m) return null
  const [, id, frame] = m
  if (frame === 'f-off') return ++offTries === 1 ? { status: 502, body: { error: 'k3d-01 did not answer in 10 seconds.' } } : { body: { groups: offTries === 2 ? everestGroups : everestGroups.map((g) => ({ ...g, state: 'ready', note: '' })) } }
  if (frame) return { wait: clusterGate, body: { groups: clusterGroups } }
  if (id === '901') { reads++; return { body: { groups: passwordGroups } } }
  if (id === '902') return { body: { groups: maskedGroups } }
  if (id === '903') return { body: { groups: [] } }
  return { body: { groups: passwordGroups.slice(0, 3) } }
}
export function stubPasswords() {
  const was = window.fetch
  window.fetch = async (input, init) => {
    const a = answer(typeof input === 'string' ? input : input?.url || '')
    if (!a) return was(input, init)
    if (a.wait) await a.wait
    const status = a.status || 200
    return { ok: status < 300, status, headers: { get: () => 'application/json' }, json: async () => a.body, text: async () => JSON.stringify(a.body) }
  }
}

function place(width, height = 800) {
  const host = document.createElement('div')
  host.style.cssText = `position:fixed;left:0;top:0;width:${width}px;height:${height}px;visibility:hidden`
  document.body.appendChild(host)
  return host
}
const btn = (root, name) => [...root.querySelectorAll('button')].find((b) => (b.getAttribute('aria-label') || b.textContent.trim()) === name)
const spills = (root) => [...root.querySelectorAll('*')].filter((e) => !e.closest('.sr-only') && e.scrollWidth > e.clientWidth + 1 && e.clientWidth > 0 && getComputedStyle(e).overflowX === 'visible' && getComputedStyle(e).display !== 'inline')

async function drivePanel() {
  const host = place(1280)
  const root = createRoot(host)
  const opened = []
  const draw = (deploying) => root.render(<StrictMode><ThemeProvider>
    <StackPasswords stackId={901} stackName="orders lab" deploying={deploying} onOpen={(g) => opened.push(g.id)} canOpen={(g) => g.nodeIds.length > 0} onClose={() => {}} shownMs={600} />
  </ThemeProvider></StrictMode>)
  draw(false)
  const group = (id) => host.querySelector(`[data-password-group="${id}"]`)
  await until('the groups', () => group('n-pxc'))

  // The clusters are asked on their own: one still reading and one that failed hold nothing up.
  await until('the failed cluster', () => /did not answer/.test(group('k-off')?.textContent || ''))
  need(/Reading this cluster/.test(group('k-ok').textContent), 'a cluster being read does not say so')
  need(group('n-pmm') && btn(host, 'Copy the password of admin on pmm-01'), 'the other groups wait for the clusters')
  need(/appear after deploy/.test(group('n-vk').textContent), 'an undeployed node does not say when its passwords appear')
  btn(host, 'Try again to read k3d-01').click()
  // Read in part: why, what is known all the same, and Try again — which replaces every group of it.
  await until('the cluster after Try again', () => group('k8s:f-off:everest/db1'))
  need(/is stopped/.test(group('k8s:f-off').textContent) && group('k8s:f-off').querySelector('[data-account="admin"]'), 'a cluster that could not be read hides the account recorded for it')
  btn(host, 'Try again to read db1').click()
  await until('both of its groups read again', () => !btn(host, 'Try again to read db1') && !btn(host, 'Try again to read k3d-01') && !/is stopped/.test(host.textContent))
  need(host.querySelectorAll('[data-password-group^="k8s:f-off"]').length === 2, 'Try again doubled or lost a group of the cluster')
  need(/installed by hand/.test(group('k-adm').textContent) && btn(host, 'Open node kubeadm-01'), 'a group with a note and no accounts lacks its note or Open node')
  letCluster()
  await until('the slow cluster', () => group('k-ok/pxc/cluster1'))
  need(!group('k-ok'), 'the cluster\'s placeholder stayed beside its databases')
  need(group('k-ok/pxc/cluster1').textContent.includes('pxc/cluster1-secrets'), 'a Kubernetes row does not say where it was read')
  need(host.querySelector('[data-initial]')?.textContent.includes('initial'), 'no "initial" marker')

  // Masked: no value is anywhere in the page, its attributes included.
  need(!SAMPLE.test(host.innerHTML), 'a password is in the page before anything is shown')
  need([...host.querySelectorAll('[data-account] [data-secret]')].length >= 6, 'the values are not marked for the mirror')

  // Folded internal accounts, which the search finds.
  need(!group('n-pxc').querySelector('[data-account="repl"]'), 'an internal account is listed unfolded')
  const more = [...group('n-pxc').querySelectorAll('button')].find((b) => b.textContent.includes('2 more'))
  need(more?.getAttribute('aria-expanded') === 'false', 'no "2 more" on a group with two internal accounts')
  more.click()
  await until('the unfolded account', () => group('n-pxc').querySelector('[data-account="repl"]'))
  more.click()
  await until('the folded account', () => !group('n-pxc').querySelector('[data-account="repl"]'))
  const find = host.querySelector('input')
  type(find, 'replication pxc')
  await until('the search to find repl', () => host.querySelectorAll('[data-account]').length === 1 && host.querySelector('[data-account="repl"]'))
  type(find, 'sample-app-93')
  await until('a search for a password to find nothing', () => /No account or node matches/.test(host.textContent))
  find.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }))
  await until('Escape to clear the search', () => find.value === '' && group('n-pmm'))

  // Show and Hide one; Copy while masked; a command without the password.
  const copied = []
  Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: async (t) => { copied.push(t) } } })
  btn(host, 'Show the password of app on pxc-cluster-01').click()
  await until('one shown password', () => host.textContent.includes('sample-app-93'))
  need(!host.textContent.includes('sample-root-41'), 'Show showed another account too')
  btn(host, 'Hide the password of app on pxc-cluster-01').click()
  await until('it hidden again', () => !host.textContent.includes('sample-app-93'))
  btn(host, 'Copy the password of app on pxc-cluster-01').click()
  btn(host, 'Copy the command to sign in as app on pxc-cluster-01').click()
  type(find, 'pxc-cluster')
  await until('the search', () => !group('n-pmm'))
  btn(host, 'Copy all listed passwords').click()
  await until('three copies', () => copied.length === 3)
  need(copied[0] === 'sample-app-93' && !SAMPLE.test(copied[1]), `copied ${JSON.stringify(copied.slice(0, 2))}`)
  need(copied[2].includes('sample-repl-16') && !copied[2].includes('sample-pmm-35!'), 'Copy all is not what is listed, the folded accounts included')
  type(find, '')
  await until('the whole list', () => group('n-pmm'))

  // Show all ends by itself (its 30 seconds are 0.6 here).
  btn(host, 'Show all passwords for 30 seconds').click()
  await until('every password', () => ['sample-app-93', 'sample-pmm-35!', 'sample-k8s-root-12'].every((v) => host.textContent.includes(v)))
  need(btn(host, 'Hide all passwords'), 'Show all did not become Hide all')
  await until('them hidden again', () => !SAMPLE.test(host.textContent))
  need(btn(host, 'Show all passwords for 30 seconds'), 'Hide all did not go back to Show all')

  const link = host.querySelector(`a[href="https://${location.hostname}:8443/"]`)
  need(link?.target === '_blank' && /noreferrer/.test(link.rel), 'a sign-in page does not open in a new tab without a referrer')
  need(host.textContent.includes("dbcanvas passwords 'orders lab'"), 'the terminal command does not quote the name')
  btn(host, 'Open node pxc-cluster-01').click()
  need(opened.join() === 'n-pxc', 'Open node does not open the group')

  // A deploy that ends reads the list again.
  const before = reads
  draw(true); await nap(50)
  need(reads === before, 'a deploy that starts reads the list')
  draw(false)
  await until('a read after the deploy', () => reads > before)
  root.unmount(); host.remove()

  // A guest while the host hides secrets.
  const g = place(1280)
  const groot = createRoot(g)
  groot.render(<ThemeProvider><StackPasswords stackId={902} stackName="lab" guest openLink={() => {}} onClose={() => {}} /></ThemeProvider>)
  await until('the guest\'s list', () => g.querySelector('[data-account="app"]'))
  need(/Hidden by the host/.test(g.textContent) && !g.textContent.includes('•'), 'a guest is not told the host hides the passwords')
  need(![...g.querySelectorAll('button')].some((b) => /^(Show|Copy) the password/.test(b.getAttribute('aria-label') || '')), 'a guest is offered a hidden password')
  need(btn(g, 'Copy all listed passwords').disabled && btn(g, 'Show all passwords for 30 seconds').disabled, 'Copy all and Show all are offered with everything hidden')
  need(!g.querySelector('a[target="_blank"]') && btn(g, 'Open the sign-in page of admin on pmm-01'), 'a guest gets a link their browser cannot reach')
  need(!g.textContent.includes('In a terminal'), 'a guest is offered the host\'s terminal')
  groot.unmount(); g.remove()

  const e = place(1280)
  const eroot = createRoot(e)
  eroot.render(<ThemeProvider><StackPasswords stackId={903} stackName="lab" onClose={() => {}} /></ThemeProvider>)
  await until('the empty stack\'s sentence', () => /No accounts yet/.test(e.textContent))
  eroot.unmount(); e.remove()
}

// The panel in the editor: under the toolbar and inside the page at every width, in place of the
// Properties column, and closed with Escape.
async function driveEditor() {
  const auth = { phase: 'authed', user: { id: 1, username: 'owner' }, guest: null, refresh: async () => {}, logout: async () => {}, setUser: () => {} }
  for (const width of [1440, 1024, 720, 480]) {
    const host = place(width, 760)
    const root = createRoot(host)
    root.render(<ThemeProvider><AuthContext.Provider value={auth}><TerminalProvider><PageVisibleProvider visible>
      <StackEditor stackId={77} templates={[]} onBack={() => {}} />
    </PageVisibleProvider></TerminalProvider></AuthContext.Provider></ThemeProvider>)
    const open = await until(`${width} px: the Passwords button`, () => btn(host, 'Passwords'))
    need(open.getAttribute('aria-expanded') === 'false', 'Passwords says it is open')
    open.click()
    const panel = () => host.querySelector('[data-stack-passwords]')
    await until(`${width} px: the panel's accounts`, () => panel()?.querySelector('[data-account]'))
    btn(host, 'Show all passwords for 30 seconds').click()
    await nap(250)
    const bar = host.querySelector('[data-tip-avoid].ui-card')
    const p = panel().getBoundingClientRect(), b = bar.getBoundingClientRect()
    need(p.top >= b.bottom, `${width} px: the panel is over the toolbar (${Math.round(p.top)} < ${Math.round(b.bottom)})`)
    need(p.left >= 0 && p.right <= width && p.bottom <= 760, `${width} px: the panel leaves the page (${Math.round(p.left)}–${Math.round(p.right)}, to ${Math.round(p.bottom)})`)
    for (const [name, el] of [['toolbar', bar], ['panel', panel()]]) {
      const out = [...el.querySelectorAll('button, a')].filter((x) => x.getBoundingClientRect().right > el.getBoundingClientRect().right + 1)
      need(!out.length, `${width} px: ${out.length} control(s) outside the ${name}: ${out.map((x) => x.getAttribute('aria-label') || x.textContent).join(', ')}`)
    }
    const spill = spills(panel())
    need(!spill.length, `${width} px: text runs out of its box: ${spill.map((x) => x.textContent.slice(0, 40)).join(' | ')}`)
    need(open.getAttribute('aria-expanded') === 'true', 'the open panel\'s button does not say so')
    // Open node: the node's own panel, in place of this one.
    btn(host, 'Open node intranet-01').click()
    await until(`${width} px: the node's panel`, () => !panel() && host.querySelector('[data-side-panel]')?.textContent.includes('intranet-01'))
    btn(host, 'Passwords').click()
    await until(`${width} px: Passwords in place of the node's panel`, () => panel() && !host.querySelector('[data-side-panel]'))
    // The Table view has it too, and Escape closes it.
    ;[...host.querySelectorAll('button')].find((x) => x.querySelector('span')?.textContent === 'Table')?.click()
    await nap(60)
    need(panel(), 'the Table view closed the panel')
    dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }))
    await until(`${width} px: Escape to close the panel`, () => !panel())
    ;[...host.querySelectorAll('button')].find((x) => x.querySelector('span')?.textContent === 'Canvas')?.click()
    await nap(60)
    root.unmount(); host.remove()
  }
}

export async function driveStackPasswords() {
  stubPasswords()
  await drivePanel()
  await driveEditor()
}
