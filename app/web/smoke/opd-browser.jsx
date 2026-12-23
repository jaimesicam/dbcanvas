// The Operator debugger in a browser: the targets it lists, a session's socket that answers, and a
// drive through what the shell does with a stop. Used by browser.jsx.
import { createRoot } from 'react-dom/client'
import OperatorDebugger from '../src/pages/OperatorDebugger.jsx'
import { PageVisibleProvider } from '../src/lib/usePolling.jsx'

export const opdTarget = {
  src: 'live:1/f1', stackId: 1, frameId: 'f1', stackName: 'od-pxc', label: 'odpxc-1', operator: 'pxc', operatorVer: '1.20.0', cluster: 'k3d-odpxc', cr: 'odpxc', namespace: 'default', level: 'step', canMake: false,
  controllers: [{ name: 'pxc-controller', label: 'Cluster', kind: 'PerconaXtraDBCluster', main: true, reconcile: 'pxc.(*ReconcilePerconaXtraDBCluster).Reconcile', file: 'pkg/controller/pxc/controller.go', line: 193,
    steps: [{ id: 'deploy', name: 'Deploy', func: 'pxc.(*ReconcilePerconaXtraDBCluster).deploy', hint: 'writes the StatefulSets', from: 'curated' }] }],
}
const watchOnly = { ...opdTarget, src: 'live:2/f1', stackId: 2, stackName: 'plain-pg', label: 'k3d-00', operator: 'cnpg', operatorVer: '1.28.0', level: 'watch', why: 'CloudNativePG can only be watched.', controllers: [] }

export function opdPayload(url) {
  if (!url.includes('/opdebug/')) return null
  if (url.includes('/targets')) return { targets: [opdTarget, watchOnly] }
  if (url.includes('/passes')) return { passes: [], tiles: {}, errors: [], loops: [], controllers: opdTarget.controllers }
  return {}
}

const state = {
  status: 'watching', level: 'watch', stop: null, stops: [], markers: [], groups: {}, trace: { on: false, budgetPct: 2 }, idleSeconds: 300, stoppedMs: 0, queues: [], halted: [], skip: [],
  viewers: [{ id: 'a', name: 'Jaime', you: true }, { id: 'b', name: 'Ann' }], driver: 'a', target: opdTarget,
}
export const opdStop = () => ({ n: 1, at: Date.now() - 42000, reason: 'marker', goroutine: 312, frames: [{ i: 0, name: 'pxc.(*ReconcilePerconaXtraDBCluster).deploy', file: 'pkg/controller/pxc/controller.go', line: 420, hasSource: true, own: true }],
  pass: { controller: 'pxc-controller', kind: 'PerconaXtraDBCluster', object: 'default/odpxc', why: { text: 'Resync', how: 'inferred' }, frame: 1 } })

// OpdSocket is the server's end of a session, as far as the shell needs one.
export const opdSockets = []
export class OpdSocket {
  constructor() {
    this.readyState = 0
    this.state = { ...state }
    this.asked = []
    opdSockets.push(this)
    setTimeout(() => { if (this.readyState === 3) return; this.readyState = 1; this.onopen?.(); this.tell({ type: 'state', state: this.state }); this.tell({ type: 'log', line: { at: Date.now(), kind: 'info', by: 'Jaime', text: 'watching the operator' } }) }, 0)
  }
  tell(m) { this.onmessage?.({ data: JSON.stringify(m) }) }
  set(more) { this.state = { ...this.state, ...more }; this.tell({ type: 'state', state: this.state }) }
  stopNow() {
    const stop = opdStop()
    this.set({ status: 'stopped', stop, stops: [stop], resumeAt: Date.now() + 258000, halted: ['pxc-controller', 'pxcbackup-controller'], queues: [{ controller: 'pxcbackup-controller', depth: 2 }] })
    this.tell({ type: 'stop', stop })
  }
  send(text) {
    const m = JSON.parse(text)
    this.asked.push(m)
    setTimeout(() => {
      if (m.cmd === 'attach') this.set({ status: 'running' })
      if (m.cmd === 'level') this.set({ level: m.level })
      if (m.cmd === 'continue') this.set({ status: 'running', stop: null, stoppedMs: 42000, resumeAt: 0 })
      if (m.cmd === 'more') this.set({ resumeAt: this.state.resumeAt + m.seconds * 1000 })
      if (m.cmd === 'refused') this.tell({ type: 'reply', id: m.id, ok: false, error: 'no' })
      else this.tell({ type: 'reply', id: m.id, ok: true, data: {} })
    }, 0)
  }
  close() { this.readyState = 3; this.onclose?.() }
  addEventListener() {} removeEventListener() {}
}

export async function driveOpDebugger() {
  const host = document.createElement('div')
  document.body.appendChild(host)
  const from = opdSockets.length
  createRoot(host).render(<PageVisibleProvider visible><OperatorDebugger /></PageVisibleProvider>)
  const until = async (what, fn) => { for (let i = 0; i < 120; i++) { const v = fn(); if (v) return v; await new Promise((r) => setTimeout(r, 25)) } throw new Error(`${what} never came. On screen: ${host.textContent.slice(0, 500)}`) }
  const button = (name, root = host) => [...root.querySelectorAll('button')].find((b) => (b.getAttribute('aria-label') || b.textContent).trim().startsWith(name))
  const press = async (name, root) => (await until(`the button ${name}`, () => { const b = button(name, root); return b && !b.disabled ? b : null })).click()
  await until('the watched operator', () => host.textContent.includes('never stopped this session') && host.textContent.includes('Watch touches nothing.'))
  const chosen = (id) => host.querySelector(`#opd-tab-${id}`)?.getAttribute('aria-selected') === 'true'
  if (!chosen('passes')) throw new Error('it does not open on Passes')

  await press('Step: stops it'.slice(0, 5), host.querySelector('[role="radiogroup"]'))
  // Another mount of the page has a socket of its own: ours is the one that was asked.
  const ws = await until('a command', () => opdSockets.slice(from).find((s) => s.asked.length))
  await until('the Step level', () => ws.state.level === 'step' && chosen('step') && host.textContent.includes('Nothing will stop it yet'))
  if (ws.asked.map((m) => m.cmd).filter((c) => c === 'attach' || c === 'level').join() !== 'attach,level') throw new Error(`asked ${ws.asked.map((m) => m.cmd)}`)

  host.querySelector('#opd-tab-passes').click()
  await until('Passes', () => chosen('passes'))
  ws.stopNow()
  await until('the stop, on the Step tab', () => chosen('step') && /stopped 0:4\d/.test(host.textContent) && host.textContent.includes('2 changes waiting (pxcbackup-controller 2)'))
  const left = () => /in (\d+):(\d\d)\./.exec(host.textContent)
  const was = left()
  await press('+5 min')
  await until('five minutes more', () => Number(left()?.[1]) >= Number(was[1]) + 4)
  await press('Finish this pass')
  await until('the command', () => ws.asked.some((m) => m.cmd === 'finishPass' && m.stay === false))
  await press('Continue')
  await until('running again', () => host.textContent.includes('running') && host.textContent.includes('stopped for 0:42 this session'))

  await press('Session')
  const menu = await until('the session menu', () => document.querySelector('[role="dialog"][aria-label="Session settings"]'))
  menu.querySelector('[role="switch"][aria-label="Allow function calls"]').click()
  await until('the switch', () => ws.asked.some((m) => m.cmd === 'allowCalls' && m.on === true))
  dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
  await until('the menu closed', () => !document.querySelector('[role="dialog"][aria-label="Session settings"]'))

  // Somebody else takes over: commands wait for Take over.
  ws.set({ driver: 'b' })
  await until('the other driver', () => host.textContent.includes('Driving: Ann') && button('Trace', host.querySelector('[role="radiogroup"]')).disabled)
  await press('Take over')
  await until('taking over', () => ws.asked.some((m) => m.cmd === 'take'))

  // The socket is lost and comes back by itself.
  ws.close()
  await until('the loss is said', () => host.textContent.includes('connection lost'))
  await until('a new socket', () => host.textContent.includes('never stopped this session'))
}
