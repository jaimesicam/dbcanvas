import { useMemo, useState } from 'react'
import { Card, Button, Badge, inputCls } from '../ui.jsx'
import { pktPeersToPath, pktProtosText } from '../../lib/pktTaps.js'

// PeersPanel is Peers seen (7.0 of the spec): every host one tap talked to, by name when it
// is a node of a stack, with what it spoke, how many connections and how many errors. It
// is the route from "see what is there" to "follow it end to end": tick the peers to listen
// on as well, and Capture again with these tapped opens the path form with the tap's own
// node and the ticked nodes filled in.
//
// A peer that is not a node of a stack (an address outside every stack, a client on the
// host) cannot be tapped, so it has no checkbox to tick; one that was already tapped in
// this capture says so.
//
// onCaptureAgain(keys) receives 'stackId:nodeId' keys, the tap's node first.
export function PeersPanel({ cap, onCaptureAgain }) {
  const taps = (cap?.taps || []).filter((t) => (t.peers || []).length > 0 || t.state === 'ready')
  const [tapId, setTapId] = useState('')
  const [ticked, setTicked] = useState({})
  const tap = taps.find((t) => t.id === tapId) || taps[0]
  const peers = useMemo(() => (tap?.peers || []).slice().sort((a, b) =>
    (b.errors - a.errors) || (b.frames - a.frames) || String(a.name || a.ip).localeCompare(String(b.name || b.ip))), [tap])
  if (!tap) return null

  const keys = pktPeersToPath(tap, peers, ticked)
  const own = tap.stackId && tap.nodeId ? 1 : 0
  const n = keys.length - own
  const label = n > 0 ? `Capture again with ${keys.length} taps` : 'Capture again with these tapped'
  const pickTap = (id) => { setTapId(id); setTicked({}) }

  return (
    <Card
      title="Peers seen"
      subtitle={`Every host ${tap.label} talked to. Tick the ones to listen on as well.`}
      action={taps.length > 1 ? (
        <label className="flex items-center gap-1.5 text-xs text-muted">
          Tap
          <select className={`${inputCls} w-44 py-1`} value={tap.id} onChange={(e) => pickTap(e.target.value)}>
            {taps.map((t) => <option key={t.id} value={t.id}>{t.id} · {t.label}</option>)}
          </select>
        </label>
      ) : null}
    >
      {peers.length === 0 ? (
        <div className="py-4 text-center text-xs text-muted">{tap.label} talked to no other host in this capture.</div>
      ) : (
        <ul className="space-y-1" aria-label={`Peers of ${tap.label}`}>
          {peers.map((p) => {
            const canTap = !!(p.stackId && p.nodeId)
            const id = `pkt-peer-${tap.id}-${p.ip.replace(/[^a-zA-Z0-9]/g, '-')}`
            return (
              <li key={p.ip} className={`rounded-md border px-2 py-1.5 text-xs ${ticked[p.ip] ? 'border-primary/50 bg-primary/5' : 'bg-bg'}`}>
                <div className="flex flex-wrap items-center gap-2">
                  <input id={id} type="checkbox" disabled={!canTap} checked={!!ticked[p.ip]}
                    aria-describedby={canTap ? undefined : `${id}-why`}
                    onChange={(e) => setTicked((t) => ({ ...t, [p.ip]: e.target.checked }))} />
                  <label htmlFor={id} className={`font-medium ${canTap ? 'cursor-pointer' : ''}`}>{p.name || p.ip}</label>
                  {p.name && <span className="font-mono text-[10px] text-muted">{p.ip}</span>}
                  {p.type && <span className="text-muted">· {p.type}</span>}
                  {p.tapped && <Badge tone="success">tapped</Badge>}
                  {!canTap && <span id={`${id}-why`} className="text-[10px] text-muted">not a node of a stack</span>}
                  {p.errors > 0 && <span className="ml-auto text-danger">{p.errors.toLocaleString()} error{p.errors === 1 ? '' : 's'}</span>}
                </div>
                <div className="mt-0.5 pl-6 text-muted">
                  {pktProtosText(p.protos) || 'no decoded protocol'}
                  {' · '}{p.connections.toLocaleString()} connection{p.connections === 1 ? '' : 's'}
                  {' · '}{p.frames.toLocaleString()} frames
                </div>
              </li>
            )
          })}
        </ul>
      )}
      <div className="mt-3 flex flex-wrap items-center gap-2">
        <Button size="sm" variant="primary" disabled={n === 0}
          why="Tick at least one peer that is a node of a stack"
          onClick={() => onCaptureAgain?.(keys)}>
          {label}
        </Button>
        <span className="text-[11px] text-muted">
          Opens the A path form with {own ? `${tap.label} and the ticked nodes` : 'the ticked nodes'} as taps.
        </span>
      </div>
    </Card>
  )
}
