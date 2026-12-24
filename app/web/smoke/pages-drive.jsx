// Single pages driven in a real browser: what a menu lies over, what a button brings into view,
// what a page hides, and a long word in a narrow card.
import { createRoot } from 'react-dom/client'
import { ThemeProvider } from '../src/theme/ThemeProvider.jsx'
import { TerminalProvider } from '../src/terminal/TerminalProvider.jsx'
import { AuthContext } from '../src/auth/AuthProvider.jsx'
import { PageVisibleProvider } from '../src/lib/usePolling.jsx'
import { ActivityCard } from '../src/components/StacksHome.jsx'
import { StackEditor } from '../src/pages/StackDesigner.jsx'
import DataGenerator from '../src/pages/DataGenerator.jsx'
import SampleCode from '../src/pages/SampleCode.jsx'

const nap = (ms) => new Promise((r) => setTimeout(r, ms))
const until = async (what, fn) => {
  for (let i = 0; i < 120; i++) { const v = fn(); if (v) return v; await nap(25) }
  throw new Error(`never saw ${what}`)
}
const need = (ok, what) => { if (!ok) throw new Error(what) }
const PW = 'sample-pw"1'
const BODY = `password = ${JSON.stringify(PW)}\n`

function answer(url) {
  if (url.includes('/api/datagen/connections')) return [{ stackId: 5, stackName: 'lab', nodeId: 'vk', label: 'valkey-01', engine: 'valkey' }]
  if (url.includes('/valkey/preview')) return { commands: Array.from({ length: 8 }, (_, i) => `HSET user:${i} name someone`) }
  if (url.includes('/samplecode/generate')) {
    return { title: 'Python', explain: '', dir: '/root/x', runCmd: 'python crud.py', deps: [], requires: [],
      files: [{ name: 'crud.py', lang: 'python', body: BODY }], secrets: [JSON.stringify(PW).slice(1, -1), PW] }
  }
  return null
}

const auth = { phase: 'authed', user: { id: 1, username: 'owner' }, guest: null, refresh: async () => {}, logout: async () => {}, setUser: () => {} }
function show(css, what) {
  const host = document.createElement('div')
  host.style.cssText = `position:fixed;left:0;top:0;z-index:99999;overflow:auto;background:#fff;${css}`
  document.body.appendChild(host)
  const root = createRoot(host)
  root.render(<ThemeProvider><AuthContext.Provider value={auth}><TerminalProvider><PageVisibleProvider visible>{what}</PageVisibleProvider></TerminalProvider></AuthContext.Provider></ThemeProvider>)
  return [host, () => { root.unmount(); host.remove() }]
}
const btn = (root, name) => [...root.querySelectorAll('button')].find((b) => name.test(b.textContent))

// The lifetime menu lies over the Infrastructure Library, all of it.
async function driveLifetime() {
  const [host, close] = show('width:1200px;height:800px', <StackEditor stackId={77} templates={[]} onBack={() => {}} />)
  const library = await until('the library', () => host.querySelector('[data-library]'))
  ;(await until('the lifetime', () => btn(host, /^TTL 4h/))).click()
  const menu = await until('its menu', () => btn(host, /^Extend by/)?.closest('[role="menu"]'))
  const m = menu.getBoundingClientRect()
  const l = library.getBoundingClientRect()
  need(m.bottom > l.top && m.left < l.right, 'the menu and the library do not meet here: nothing is checked')
  for (const item of menu.querySelectorAll('[role="menuitem"]')) {
    const r = item.getBoundingClientRect()
    if (r.bottom > innerHeight) continue
    need(menu.contains(document.elementFromPoint(r.left + 8, r.top + r.height / 2)), `"${item.textContent}" lies under something else`)
  }
  close()
}

// A preview below the visible part comes into view, and the focus stays on its button. Under this
// harness's virtual time a smooth scroll never moves, so the reader here asks for less motion.
async function driveReveal() {
  const media = window.matchMedia
  window.matchMedia = (q) => (/reduced-motion/.test(q) ? { ...media.call(window, q), matches: true, addEventListener() {}, removeEventListener() {} } : media.call(window, q))
  try { await reveal() } finally { window.matchMedia = media }
}
async function reveal() {
  const [host, close] = show('width:900px;height:420px', <DataGenerator />)
  ;(await until('the connection picker', () => host.querySelector('[aria-haspopup="listbox"]'))).click()
  ;(await until('the server', () => [...host.querySelectorAll('[role="option"]')].find((o) => /valkey-01/.test(o.textContent)))).click()
  const go = await until('Preview', () => btn(host, /^\s*Preview$/))
  host.scrollTop = 0
  go.focus({ preventScroll: true })
  go.click()
  const out = await until('the preview', () => [...host.querySelectorAll('pre')].find((p) => /HSET user:0/.test(p.textContent)))
  await until('the preview in view', () => { const r = out.getBoundingClientRect(); return r.top >= 0 && r.top < host.getBoundingClientRect().bottom - 20 })
  need(document.activeElement === go, 'the focus left the button')
  close()
}

// Sample Client Code: the password is dots until asked for, and Copy has it either way.
async function driveSecret() {
  const [host, close] = show('width:1100px;height:800px', <SampleCode />)
  const code = await until('the program', () => [...host.querySelectorAll('pre')].find((p) => /password =/.test(p.textContent)))
  need(!code.textContent.includes('sample-pw') && code.textContent.includes('•'), 'the password shows')
  let copied = ''
  const was = navigator.clipboard.writeText
  navigator.clipboard.writeText = async (t) => { copied = t }
  btn(host, /^\s*Copy$/).click()
  await nap(25)
  navigator.clipboard.writeText = was
  need(copied === BODY, 'Copy does not give the working program')
  btn(host, /Reveal password/).click()
  await until('the password', () => code.textContent.includes(JSON.stringify(PW)))
  btn(host, /Hide password/).click()
  await until('the dots again', () => !code.textContent.includes('sample-pw'))
  close()
}

// A long path in a notification wraps inside its card.
async function driveActivity() {
  const [host, close] = show('width:300px;height:400px', <ActivityCard onOpen={() => {}} items={[{ id: 1, severity: 'error', title: 'Deploy failed', createdAt: '2026-11-27T10:00:00Z',
    body: `could not read ${'/a_long_folder_name'.repeat(6)}` }]} />)
  const card = await until('the card', () => host.querySelector('[aria-label="Recent activity"]'))
  need(card.scrollWidth <= card.clientWidth + 1, `the text runs out of the card: ${card.scrollWidth} in ${card.clientWidth}`)
  close()
}

export async function drivePages() {
  const was = window.fetch
  window.fetch = async (input, init) => {
    const a = answer(typeof input === 'string' ? input : input?.url || '')
    if (!a) return was(input, init)
    return { ok: true, status: 200, headers: { get: () => 'application/json' }, json: async () => a, text: async () => JSON.stringify(a) }
  }
  await driveActivity()
  await driveSecret()
  await driveReveal()
  await driveLifetime()
}
