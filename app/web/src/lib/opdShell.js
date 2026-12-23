// opdShell.js: what the Operator debugger's header and banner say. Pure functions of the session's
// state and a clock.

export const LEVELS = [
  { id: 'watch', label: 'Watch', does: 'Touches nothing. Reads the operator’s metrics, its log and the API server.', short: 'touches nothing' },
  { id: 'trace', label: 'Trace', does: 'Adds markers that pause the operator for a moment each, usually a few milliseconds, read values and let it run on.', short: 'pauses it for moments' },
  { id: 'step', label: 'Step', does: 'Stops the operator where you say. While it is stopped, nothing in the cluster is managed.', short: 'stops it' },
]

export const plural = (n, one, many = `${one}s`) => `${n} ${n === 1 ? one : many}`

// clock is a length as m:ss, or h:mm:ss.
export function clock(ms) {
  const s = Math.max(0, Math.floor((ms || 0) / 1000))
  const two = (n) => String(n).padStart(2, '0')
  return s >= 3600 ? `${Math.floor(s / 3600)}:${two(Math.floor(s / 60) % 60)}:${two(s % 60)}` : `${Math.floor(s / 60)}:${two(s % 60)}`
}

// costText is a pause: 3.1 ms, 0.4 s, 1:12.
export function costText(us) {
  const v = Math.max(0, us || 0)
  if (v < 1000) return `${Math.round(v)} µs`
  if (v < 100000) return `${(v / 1000).toFixed(1)} ms`
  if (v < 1e6) return `${Math.round(v / 1000)} ms`
  if (v < 60e6) return `${(v / 1e6).toFixed(1)} s`
  return clock(v / 1000)
}

export const pctText = (p) => (!(p > 0) ? '0 %' : p < 0.01 ? 'under 0.01 %' : `${Number(p.toFixed(p < 1 ? 2 : 1))} %`)

// stoppedFor is how long the stop on screen has lasted.
export const stoppedFor = (state, now) => (state?.status === 'stopped' && state.stop?.at ? Math.max(0, now - state.stop.at) : 0)

// statusOf is the header's status: { tone, text, more }. conn is the socket's own state.
export function statusOf(state, conn, now) {
  if (conn === 'reconnecting') return { tone: 'warn', text: 'connection lost', more: 'connecting again' }
  if (!state) return { tone: 'muted', text: conn === 'open' ? 'reading' : 'connecting', more: '' }
  const total = state.stoppedMs || 0
  const stops = (state.stops || []).length
  const past = total > 0 ? `stopped ${stops > 1 ? `${stops} times, ` : 'for '}${clock(total)}${stops > 1 ? ' in all' : ''} this session` : 'never stopped this session'
  switch (state.status) {
    case 'stopped': return { tone: 'warn', text: `stopped ${clock(stoppedFor(state, now))}`, more: reasonText(state) }
    case 'attaching': return { tone: 'muted', text: 'attaching', more: 'to the debugger' }
    case 'running': return { tone: 'ok', text: 'running', more: past }
    case 'detached': return state.detail ? { tone: 'bad', text: 'debugger not attached', more: state.detail } : { tone: 'ok', text: 'running', more: past }
    default: return { tone: 'ok', text: 'running', more: past }
  }
}

const REASON = { marker: 'at a marker', step: 'after a step', pause: 'you paused it', panic: 'at a panic', watch: 'a value changed', snapshot: 'for a snapshot' }
export function reasonText(state) {
  const f = state?.stop?.frames?.find((x) => x.own) || state?.stop?.frames?.[0]
  const why = state?.detail || state?.stop?.detail || REASON[state?.stop?.reason || state?.reason] || ''
  return [why, f && `${f.file.split('/').pop()}:${f.line}`].filter(Boolean).join(', ')
}

const names = (list) => (list.length > 1 ? `${list.slice(0, -1).join(', ')} and ${list[list.length - 1]}` : list[0] || '')

// queueText is what waits behind a stop: "2 changes waiting (pxc-controller 1, backup 1)".
export function queueText(queues) {
  const held = (queues || []).filter((q) => q.depth > 0)
  const n = held.reduce((a, q) => a + q.depth, 0)
  return n ? `${plural(n, 'change')} waiting (${held.map((q) => `${q.controller} ${q.depth}`).join(', ')})` : 'no change waiting yet'
}

// bannerOf is the line under the tabs: { tone, title, text, left (0..1 of the wait gone), acts }.
// acts: more | finish | continue | make | attach | retrace | budget.
export function bannerOf(state, target, now, { level = state?.level || 'watch' } = {}) {
  if (!state) return null
  if (state.status === 'stopped') {
    const halted = state.halted || []
    const held = `${halted.length ? `${plural(halted.length, 'controller')} halted (${names(halted)})` : 'every controller halted'}, ${queueText(state.queues)}.`
    const idle = (state.idleSeconds || 0) * 1000
    const left = state.resumeAt ? Math.max(0, state.resumeAt - now) : 0
    const back = state.resumeAt ? `Runs on by itself in ${clock(left)}.` : 'It stays stopped until somebody continues it.'
    return { tone: 'warn', title: 'Nothing is being managed while it is stopped:', text: held, back, left: state.resumeAt && idle ? Math.min(1, Math.max(0, 1 - left / Math.max(idle, left))) : null,
      acts: ['continue', ...(state.resumeAt ? ['more'] : []), ...(state.stop?.pass ? ['finish'] : [])] }
  }
  if (state.status === 'attaching') return { tone: 'info', title: 'Attaching to the operator’s debugger.', text: 'The operator goes on working meanwhile.', acts: [] }
  if (level === 'watch' && state.status === 'detached' && state.detail && target?.level === 'step') return { tone: 'bad', title: 'The debugger is not attached:', text: `${state.detail}. The passes are still watched.`.replace('..', '.'), acts: ['attach'] }
  if (level === 'watch') {
    const only = target?.level === 'watch'
    const why = only ? ` ${target.making ? 'It is being made debuggable now.' : target.why || 'This operator runs without a debug build, so Trace, Step and Snapshot are not available.'}` : ' Trace adds markers that pause it for a moment each. Only Step stops it.'
    const kept = !only && state.saved ? ` ${plural(state.saved, 'marker')} saved, armed at Trace or Step.` : ''
    return { tone: 'info', title: 'Watch touches nothing.', text: `Passes are read from the operator’s own metrics and log, so the cluster stays managed.${why}${kept}`, acts: only && target.canMake && !target.making ? ['make'] : [] }
  }
  if (state.status === 'detached' || state.status === 'watching') {
    return { tone: state.detail ? 'bad' : 'info', title: 'The debugger is not attached.', text: `${state.detail ? `${state.detail} ` : ''}${state.saved ? `${plural(state.saved, 'marker')} saved, armed when it is attached.` : 'Attaching does not stop the operator.'}`, acts: ['attach'] }
  }
  const armed = (state.markers || []).filter((m) => !m.off)
  if (level === 'trace') {
    const t = state.trace || {}
    if (t.tripped) return { tone: 'bad', title: 'Markers were taken out: they cost too much.', text: typeof t.tripped === 'string' ? t.tripped : `They held the operator for ${pctText(t.sharePct)} of the time, over the budget of ${pctText(t.budgetPct)}.`, acts: ['retrace', 'budget'] }
    const n = armed.filter((m) => m.kind === 'trace').length
    return { tone: 'info', title: `Paused ${costText(t.pausedUs)} in total by ${plural(t.markers ?? n, 'marker')}.`, text: `${plural(t.hits || 0, 'hit')}, ${pctText(t.sharePct)} of the last five minutes; the budget is ${pctText(t.budgetPct || 10)}. After each it runs on by itself.${t.setupUs > 1e5 ? ` Placing the markers paused it for ${costText(t.setupUs)} more.` : ''} Times are of this debug build, which is slower than the release.`, acts: [] }
  }
  const stops = armed.filter((m) => m.kind !== 'trace')
  const bad = stops.filter((m) => !m.verified).length
  return { tone: 'info', title: 'The operator is running.', text: stops.length ? `It stops at ${stops.length === 1 ? 'the marker' : `any of ${stops.length} markers`} below${bad ? `; ${bad} could not be placed` : ''}. Make it reconcile to have a pass now.` : 'Nothing will stop it yet: put a stop on a line or on a step of the pass, then make it reconcile.', acts: [] }
}

// whoText is who drives and who looks on.
export function whoText(state) {
  const all = state?.viewers || []
  const d = all.find((v) => v.id === state.driver)
  const rest = all.length - (d ? 1 : 0)
  return [d ? `Driving: ${d.you ? 'you' : d.name || 'somebody'}` : all.length ? 'Nobody drives' : '', rest > 0 && `${rest} watching`].filter(Boolean).join(' · ')
}
// drivingOf: this browser may give commands. Nobody driving, the first command takes it.
export const drivingOf = (state) => { const d = (state?.viewers || []).find((v) => v.id === state?.driver); return !d || !!d.you }

// logText is the log as it is copied.
export const logText = (lines, fmt) => (lines || []).map((l) => `${fmt(l.at)}  ${l.by ? `${l.by}: ` : ''}${l.text}`).join('\n')
export const logMatch = (lines, q, kinds) => {
  const w = q.trim().toLowerCase().split(/\s+/).filter(Boolean)
  return (lines || []).filter((l) => (!kinds || kinds === 'all' || (kinds === 'problems' ? l.kind === 'warn' || l.kind === 'error' : l.kind !== 'output'))
    && w.every((x) => `${l.by || ''} ${l.text}`.toLowerCase().includes(x)))
}

export const targetName = (t) => (t ? [t.stackName || t.cluster, t.stackName && t.label !== t.stackName ? t.label : ''].filter(Boolean).join(' · ') : '')
const OPERATORS = { pxc: 'PXC operator', ps: 'PS operator', psmdb: 'PSMDB operator', pg: 'PG operator', cnpg: 'CloudNativePG', pgo: 'Crunchy PGO', everest: 'OpenEverest' }
export const operatorName = (t) => [OPERATORS[t?.operator] || t?.operator, t?.operatorVer].filter(Boolean).join(' ')

// hasSource is false for the operators DBCanvas has no source of: those installed from a Helm chart.
export const hasSource = (t) => !['cnpg', 'pgo', 'everest'].includes(t?.operator)

// readable: its source is on the cluster, whatever build it runs. On Kubeadm only Make debuggable brings it.
export const readable = (t) => hasSource(t) && !t?.kubeadm && String(t?.src || '').startsWith('live:')

// mergePasses puts passes into a list, newest first; one that is already there is replaced.
export function mergePasses(list, more, max = 500) {
  const by = new Map((list || []).map((p) => [p.id, p]))
  for (const p of more || []) by.set(p.id, p)
  return [...by.values()].sort((a, b) => b.start - a.start || (a.id < b.id ? 1 : -1)).slice(0, max)
}
