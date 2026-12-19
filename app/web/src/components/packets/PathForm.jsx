import { Field, inputCls, Badge } from '../ui.jsx'
import { ENGINE_LABEL, pktTargetKey } from '../../lib/pktApi.js'
import { TOOL_HELP } from '../../lib/help.js'
import { PKT_MAX_TAPS, PKT_MIN_PATH_TAPS, pktGroupTaps, pktPathBudget } from '../../lib/pktTaps.js'

// PathForm is the A path tab of the capture card (7.0 and 7.2 of the spec): tcpdump on
// several nodes at once, started together and read as one capture on one clock.
//
// The nodes are every running node, grouped by stack, database or not: the client host,
// the server, its directory and its DNS are all places a question crosses. A tick makes a
// node a tap, in the order ticked (t1 first), because the first tap is the one the capture
// is named after and whose peers are listed first. Each tap may narrow or widen its own
// filter; the duration, packet ceiling and snaplen apply to every tap.
//
// selection: [{ key: 'stackId:nodeId', filter, allPorts, pathFilter?, role? }]. pathFilter
// and role come from a proposed path (RecipePanel): the tap's computed filter, which
// replaces its port terms, and its part in the path.

export const emptyPathOpts = () => ({ seconds: 20, packets: 50000, snaplen: 65535 })

export function PathForm({ taps, selection, setSelection, opts, setOpts, disabled = false, recording = false }) {
  const groups = pktGroupTaps(taps)
  const byKey = new Map((taps || []).map((t) => [pktTargetKey(t), t]))
  const chosen = selection.map((s) => s.key)
  const full = selection.length >= PKT_MAX_TAPS
  const budget = pktPathBudget(Math.max(selection.length, PKT_MIN_PATH_TAPS), opts.packets)
  const missing = selection.filter((s) => !byKey.has(s.key))

  const toggle = (key) => setSelection(chosen.includes(key)
    ? selection.filter((s) => s.key !== key)
    : [...selection, { key, filter: '', allPorts: false }])
  const patch = (key, p) => setSelection(selection.map((s) => (s.key === key ? { ...s, ...p } : s)))

  return (
    <div className="space-y-3">
      <p className="text-xs text-muted">
        Record on every node a question crosses, at once: the client, the server, and what the
        server depends on, such as its directory, its DNS or a proxy in front of it. Tick
        {' '}{PKT_MIN_PATH_TAPS} to {PKT_MAX_TAPS} nodes. Each tap listens on its node&apos;s own ports and on
        the well-known ports of every protocol the decoder reads (MySQL, PostgreSQL, MongoDB,
        Valkey, LDAP, Kerberos, DNS), so the server&apos;s calls to its directory are in the capture
        too. The taps start together and are read as one capture: a frame seen at two taps is
        one frame with the time it took between them.
      </p>

      {taps === null ? (
        <div className="h-16 animate-pulse rounded-lg bg-surface2" />
      ) : !groups.length ? (
        <div className="rounded-lg border bg-bg px-3 py-2 text-xs text-muted">No node is running. Deploy a stack first, or upload capture files.</div>
      ) : (
        <div className="grid grid-cols-1 gap-3 lg:grid-cols-2">
          {groups.map((g) => (
            <fieldset key={g.stackName} className="rounded-lg border bg-bg px-3 py-2" disabled={disabled}>
              <legend className="px-1 text-xs font-medium text-muted">{g.stackName}</legend>
              <ul className="space-y-1">
                {g.nodes.map((t) => {
                  const key = pktTargetKey(t)
                  const at = chosen.indexOf(key)
                  const on = at >= 0
                  const sel = on ? selection[at] : null
                  const id = `pkt-path-${key.replace(/[^a-zA-Z0-9_-]/g, '-')}`
                  return (
                    <li key={key} className={`rounded-md px-2 py-1 ${on ? 'bg-primary/5 ring-1 ring-primary/40' : ''}`}>
                      <label htmlFor={id} className="flex cursor-pointer items-center gap-2 text-sm">
                        <input id={id} type="checkbox" checked={on} disabled={!on && full}
                          onChange={() => toggle(key)} />
                        <span className="font-medium">{t.label || t.nodeId}</span>
                        <span className="min-w-0 truncate text-xs text-muted">{tapHint(t)}</span>
                        {on && sel.role && <span className="ml-auto shrink-0 text-[11px] text-muted">{sel.role}</span>}
                        {on && <span className={`${sel.role ? '' : 'ml-auto '}shrink-0`}><Badge tone="primary">{`t${at + 1}`}</Badge></span>}
                      </label>
                      {on && sel.pathFilter && !sel.allPorts && (
                        <div className="mt-1 pl-6 text-[11px] text-muted">
                          path filter{' '}
                          <code className="break-all rounded bg-surface2 px-1 font-mono text-[10px] text-fg">{sel.pathFilter}</code>
                          {' '}· your filter below is ANDed onto it
                        </div>
                      )}
                      {on && (
                        <div className="mt-1 grid grid-cols-1 gap-2 pl-6 sm:grid-cols-[1fr_auto]">
                          <input aria-label={`Extra BPF filter for ${t.label || t.nodeId}`}
                            className={`${inputCls} font-mono`} placeholder="extra BPF filter, optional"
                            value={sel.filter} onChange={(e) => patch(key, { filter: e.target.value })} />
                          <label className="flex items-center gap-1.5 text-xs">
                            <input type="checkbox" checked={sel.allPorts}
                              onChange={(e) => patch(key, { allPorts: e.target.checked })} />
                            All ports
                          </label>
                        </div>
                      )}
                    </li>
                  )
                })}
              </ul>
            </fieldset>
          ))}
        </div>
      )}

      {missing.length > 0 && (
        <p role="note" className="text-[11px] text-warning">
          {missing.length === 1 ? 'One ticked node is' : `${missing.length} ticked nodes are`} not running any more
          ({missing.map((s) => s.key).join(', ')}); untick {missing.length === 1 ? 'it' : 'them'} to start.
          <button type="button" className="ml-1 underline" onClick={() => setSelection(selection.filter((s) => byKey.has(s.key)))}>untick</button>
        </p>
      )}

      {selection.length > 0 && (
        <div className="text-xs text-muted" aria-live="polite">
          Taps:{' '}
          {selection.map((s, i) => {
            const t = byKey.get(s.key)
            return <span key={s.key}>{i > 0 && ' · '}<span className="font-mono">t{i + 1}</span> {t ? (t.label || t.nodeId) : s.key}</span>
          })}
          {selection.length < PKT_MIN_PATH_TAPS && <span className="text-warning"> — tick at least {PKT_MIN_PATH_TAPS} nodes (for one, use the One node tab)</span>}
          {full && <span> — {PKT_MAX_TAPS} is the most a capture can have</span>}
        </div>
      )}

      <fieldset className="grid grid-cols-1 gap-3 sm:grid-cols-3" disabled={disabled}>
        <Field label="Duration (s)" help={TOOL_HELP.piDuration}
          hint={recording ? 'a flight recording waits for its trigger instead: see Wait up to, below' : '1–3600, the same on every tap'}>
          <input type="number" min="1" max="3600" className={inputCls} value={opts.seconds} disabled={recording}
            onChange={(e) => setOpts({ ...opts, seconds: e.target.value })} />
        </Field>
        <Field label="Max packets per tap" help={TOOL_HELP.piMaxPackets} hint={`tcpdump -c · at most ${budget.packets.toLocaleString()} with ${budget.taps} taps`}>
          <input type="number" min="100" max="100000" className={inputCls} value={opts.packets}
            onChange={(e) => setOpts({ ...opts, packets: e.target.value })} />
        </Field>
        <Field label="Snaplen" help={TOOL_HELP.piSnaplen} hint="tcpdump -s · 65535 = whole frame">
          <input type="number" min="64" className={inputCls} value={opts.snaplen}
            onChange={(e) => setOpts({ ...opts, snaplen: e.target.value })} />
        </Field>
      </fieldset>

      <p className="text-[11px] text-muted">
        Budget for the capture: 400,000 decoded frames and 192 MB on disk, divided between the
        taps. With {budget.taps} taps each records at most {budget.packets.toLocaleString()} packets
        {budget.lowered ? ' (lowered from what is asked above)' : ''} and
        {' '}{Math.floor(budget.bytes / (1024 * 1024))} MB. The duration, the first tap to reach its
        limit, or Stop ends every tap together. Each tap&apos;s tcpdump command is shown once it starts.
      </p>
    </div>
  )
}

// tapHint says what a node is, the way the One node picker does: the engine and port of a
// database, the node type of anything else.
export function tapHint(t) {
  if (t.database) return `${ENGINE_LABEL[t.engine] || t.engine || t.type} · port ${t.port}`
  return [t.type, t.vm ? 'VM' : '', 'not a database: known ports'].filter(Boolean).join(' · ')
}
