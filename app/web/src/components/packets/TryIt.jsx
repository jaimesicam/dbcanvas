import { useEffect, useState } from 'react'
import { Card, Button, Field, inputCls } from '../ui.jsx'
import { pktApi } from '../../lib/pktApi.js'
import { pktTryItNodes } from '../../lib/pktViews.js'

// TryIt repeats a finished path capture with a network delay on one node (spec 8.6,
// POST /tryit): the same taps and the same action, the delay removed as soon as the taps
// stop, and the two captures linked (comparedWith) so they open side by side. It changes a
// running node, so it is confirmed by typing that node's name; an action that had a
// password needs it again, because it was not kept.
//
// preset is {node, ms} from the chain panel's what-if, when it asked for this.
export function TryIt({ cap, onStarted, preset }) {
  const nodes = pktTryItNodes(cap)
  const [key, setKey] = useState('')
  const [ms, setMs] = useState(200)
  const [confirm, setConfirm] = useState('')
  const [password, setPassword] = useState('')
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')

  // The recipe's own delay, when it has one, is the starting point: its role's tap and ms.
  useEffect(() => {
    setKey(''); setConfirm(''); setPassword(''); setErr('')
    if (!cap?.recipe) return
    let gone = false
    pktApi.recipe(cap.recipe).then((r) => {
      if (gone || !r?.delay) return
      const t = nodes.find((n) => n.role === r.delay.role || (r.delay.role === 'database' && n.role === 'server'))
      if (t) setKey(`${t.stackId}:${t.nodeId}`)
      setMs(r.delay.ms)
    }).catch(() => {})
    return () => { gone = true }
  }, [cap?.id]) // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => {
    if (!preset?.node) return
    const t = nodes.find((n) => n.label === preset.node)
    if (t) setKey(`${t.stackId}:${t.nodeId}`)
    if (Number(preset.ms) > 0) setMs(Number(preset.ms))
  }, [preset?.node, preset?.ms]) // eslint-disable-line react-hooks/exhaustive-deps

  const finished = cap?.state === 'ready' || cap?.state === 'error'
  if (!cap || cap.source !== 'node' || nodes.length < 2 || !finished || cap.tryIt) return null
  const node = nodes.find((n) => `${n.stackId}:${n.nodeId}` === key) || null
  const needPw = !!cap.action?.passwordGiven
  const ok = node && confirm.trim() === node.label && Number(ms) >= 1 && (!needPw || password)

  const go = async (e) => {
    e.preventDefault()
    if (!ok) return
    setErr(''); setBusy(true)
    try {
      const body = { node: { stackId: Number(node.stackId), nodeId: node.nodeId }, delayMs: Number(ms), confirm: confirm.trim() }
      if (needPw) body.password = password
      const r = await pktApi.tryIt(cap.id, body)
      setPassword(''); setConfirm('')
      onStarted?.(r.id, r)
    } catch (e2) { setErr(e2.message) } finally { setBusy(false) }
  }

  return (
    <div id="pkt-tryit">
      <Card title="Try it" subtitle="Capture again with a delay on one node, then compare the two. The delay is removed when the taps stop.">
        <form className="space-y-2" onSubmit={go}>
          <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
            <Field label="Delay on">
              <select className={inputCls} value={key} onChange={(e) => { setKey(e.target.value); setConfirm('') }}>
                <option value="">Pick a tapped node</option>
                {nodes.map((n) => <option key={n.id} value={`${n.stackId}:${n.nodeId}`}>{n.label}{n.role ? ` · ${n.role}` : ''}</option>)}
              </select>
            </Field>
            <Field label="Delay, ms" hint="on what the node sends">
              <input type="number" min="1" max="10000" className={inputCls} value={ms} onChange={(e) => setMs(e.target.value)} />
            </Field>
            <Field label={node ? `Type ${node.label} to confirm` : 'Confirm'} hint="the delay is set on a running node">
              <input className={inputCls} value={confirm} disabled={!node} autoComplete="off"
                aria-invalid={confirm && node && confirm.trim() !== node.label ? 'true' : undefined}
                onChange={(e) => setConfirm(e.target.value)} />
            </Field>
          </div>
          {needPw && (
            <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
              <Field label="The action's password, again" hint="it was not kept after the first run">
                <input type="password" className={inputCls} value={password} autoComplete="new-password" onChange={(e) => setPassword(e.target.value)} />
              </Field>
            </div>
          )}
          {err && <p role="alert" className="text-xs text-danger"><span aria-hidden="true">✕ </span>{err}</p>}
          <div className="flex flex-wrap items-center gap-2">
            <Button type="submit" variant="primary" size="sm" disabled={!ok || busy}
              why={!node ? 'Pick a node' : confirm.trim() !== node.label ? `Type ${node.label} to confirm` : needPw && !password ? 'Give the password again' : 'Give a delay of 1 ms or more'}>
              {node ? `Add ${ms} ms on ${node.label} and capture again` : 'Capture again with a delay'}
            </Button>
            <span className="text-[11px] text-muted">Same taps{cap.action ? ', same action' : ''}; a watchdog on the node removes the delay even if DBCanvas cannot.</span>
          </div>
        </form>
      </Card>
    </div>
  )
}
