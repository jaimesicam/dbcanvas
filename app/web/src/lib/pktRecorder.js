// pktRecorder.js — the flight recorder's settings on the page (spec 7.7), as data.
//
// A capture with a ring records continuously on every tap and keeps the last N seconds,
// until a trigger fires; then it keeps afterS seconds more and ends. The server's checks
// are in app/pkttrigger.go (pktValidateRecorder) and app/pktrecorder.go
// (pktRecorderSupported); the limits below are the same, so the form says what is wrong
// before the server refuses it.

export const PKT_RING_MIN_S = 5
export const PKT_RING_MAX_S = 3600 // pktMaxSeconds
export const PKT_RING_MAX_AFTER_S = 600
export const PKT_RING_MAX_WAIT_S = 3600 // pktRingMaxLife
export const PKT_MAX_TRIGGERS = 16
export const PKT_TRIGGER_MAX_FILTER = 500

// The kinds a trigger may be. log and queryrun are defined by the server and refused
// until they are built: shown, disabled, with that reason.
export const PKT_TRIGGER_KINDS = [
  { v: 'error', label: 'An error', hint: 'an engine error code or class, an LDAP or Kerberos result, a TLS alert' },
  { v: 'tcp', label: 'A TCP event', hint: 'a reset, a refused connection, or retransmissions per second' },
  { v: 'slow', label: 'A slow answer', hint: 'an exchange of a protocol taking longer than a threshold' },
  { v: 'text', label: 'A filter matches', hint: 'a frame matches a filter in the filter language of the views' },
  { v: 'log', label: 'A server log line', off: 'not available yet: the server refuses it' },
  { v: 'queryrun', label: 'A Query Runner run', off: 'not available yet: the server refuses it' },
]

// Protocols, as the decoder labels them: the server compares a trigger's proto with a
// frame's label case-insensitively ("mysql" is MySQL and MySQL/compressed), so PostgreSQL
// is "postgresql", not the engine name "postgres".
export const PKT_TRIGGER_PROTOS = [
  { v: 'mysql', label: 'MySQL' },
  { v: 'postgresql', label: 'PostgreSQL' },
  { v: 'mongodb', label: 'MongoDB' },
  { v: 'valkey', label: 'Valkey' },
  { v: 'ldap', label: 'LDAP' },
  { v: 'kerberos', label: 'Kerberos' },
  { v: 'tls', label: 'TLS (alerts)' },
]
const PROTO_LABEL = Object.fromEntries(PKT_TRIGGER_PROTOS.map((p) => [p.v, p.label]))
// An engine name (a node's engine) to the protocol a trigger names.
export const pktEngineProto = (engine) => ({ postgres: 'postgresql', postgresql: 'postgresql', mysql: 'mysql', mongodb: 'mongodb', valkey: 'valkey', ldap: 'ldap' }[String(engine || '').toLowerCase()] || '')

export const PKT_TCP_EVENTS = [
  { v: 'reset', label: 'a connection is reset (RST)' },
  { v: 'refused', label: 'a connection is refused' },
  { v: 'retrans', label: 'retransmissions reach a rate' },
]

export const emptyRecorder = () => ({ on: false, seconds: 30, afterS: 5, waitS: 600, triggers: [] })

// A new trigger of a kind, with the fields its kind asks for.
export function pktNewTrigger(kind, engine = '') {
  switch (kind) {
    case 'error': return { kind, proto: pktEngineProto(engine), code: '', class: '' }
    case 'tcp': return { kind, event: 'reset', perSecond: 10 }
    case 'slow': return { kind, proto: pktEngineProto(engine) || 'mysql', op: '', thresholdMs: 500 }
    case 'text': return { kind, filter: '' }
    default: return { kind }
  }
}

// The access-denied codes of each protocol: MySQL's ER_ACCESS_DENIED_ERROR, PostgreSQL's
// invalid_password SQLSTATE, LDAP's invalidCredentials result.
export const PKT_ACCESS_DENIED = {
  mysql: { code: '1045', text: 'MySQL 1045 (access denied)' },
  postgresql: { code: '28P01', text: 'PostgreSQL 28P01 (password authentication failed)' },
  ldap: { code: '49', text: 'LDAP 49 (invalid credentials)' },
}

// pktAccessDeniedTriggers is the "Access denied / login failed" preset for the engines of
// the nodes being recorded (engine names or protocols), one error trigger each.
export function pktAccessDeniedTriggers(engines) {
  const seen = new Set()
  const out = []
  for (const e of engines || []) {
    const proto = pktEngineProto(e) || String(e || '').toLowerCase()
    if (!PKT_ACCESS_DENIED[proto] || seen.has(proto)) continue
    seen.add(proto)
    out.push({ kind: 'error', proto, code: PKT_ACCESS_DENIED[proto].code, class: '' })
  }
  return out
}

// pktTriggerProblem says what is wrong with one trigger, '' when nothing is: the checks of
// pktValidateRecorder and pktRecorderSupported.
export function pktTriggerProblem(t) {
  switch (t?.kind) {
    case 'error':
      if (!t.proto && !String(t.class || '').trim() && !String(t.code || '').trim()) return 'an error trigger names a protocol, a class or a code'
      return ''
    case 'tcp':
      if (!['reset', 'refused', 'retrans'].includes(t.event)) return 'pick reset, refused or retransmissions'
      if (t.event === 'retrans' && !(Math.floor(Number(t.perSecond)) > 0)) return 'retransmissions need a rate above 0 per second'
      return ''
    case 'slow':
      if (!t.proto || !(Number(t.thresholdMs) > 0)) return 'a slow trigger names a protocol and a threshold in ms'
      return ''
    case 'text': {
      const f = String(t.filter || '')
      if (!f.trim()) return 'write the filter that fires it'
      if (f.length > PKT_TRIGGER_MAX_FILTER) return `a filter is at most ${PKT_TRIGGER_MAX_FILTER} characters`
      return ''
    }
    case 'log':
    case 'queryrun':
      return `the ${t.kind} trigger is not available yet`
    default:
      return 'pick what fires it'
  }
}

const intIn = (v, lo, hi) => {
  const n = Number(v)
  return Number.isInteger(n) && n >= lo && n <= hi
}

// pktRecorderProblem says why a recording cannot start, '' when it can (or it is off).
export function pktRecorderProblem(rec) {
  if (!rec?.on) return ''
  if (!intIn(rec.seconds, PKT_RING_MIN_S, PKT_RING_MAX_S)) return `Keep between ${PKT_RING_MIN_S} and ${PKT_RING_MAX_S} seconds before the trigger`
  if (!intIn(rec.afterS, 0, PKT_RING_MAX_AFTER_S)) return `Keep 0 to ${PKT_RING_MAX_AFTER_S} seconds after the trigger`
  if (!intIn(rec.waitS, 1, PKT_RING_MAX_WAIT_S)) return `Wait 1 to ${PKT_RING_MAX_WAIT_S} seconds for the trigger`
  const ts = rec.triggers || []
  if (!ts.length) return 'Add at least one trigger: what ends the recording'
  if (ts.length > PKT_MAX_TRIGGERS) return `At most ${PKT_MAX_TRIGGERS} triggers`
  for (let i = 0; i < ts.length; i++) {
    const p = pktTriggerProblem(ts[i])
    if (p) return `Trigger ${i + 1}: ${p}`
  }
  return ''
}

// pktTriggerBody is one trigger as the server reads it: only its kind's fields, numbers as
// numbers, nothing empty.
export function pktTriggerBody(t) {
  const s = (v) => String(v ?? '').trim()
  switch (t.kind) {
    case 'error': {
      const b = { kind: 'error' }
      if (s(t.proto)) b.proto = s(t.proto)
      if (s(t.code)) b.code = s(t.code)
      if (s(t.class)) b.class = s(t.class)
      return b
    }
    case 'tcp': {
      const b = { kind: 'tcp', event: t.event }
      if (t.event === 'retrans') b.perSecond = Math.floor(Number(t.perSecond))
      return b
    }
    case 'slow': {
      const b = { kind: 'slow', proto: s(t.proto), thresholdMs: Number(t.thresholdMs) }
      if (s(t.op)) b.op = s(t.op)
      return b
    }
    case 'text': return { kind: 'text', filter: s(t.filter) }
    default: return { kind: t.kind }
  }
}

// pktRecorderBody is what a recording adds to the start body: the ring, the triggers, and
// seconds (how long it may wait for a trigger). null when the recorder is off.
export function pktRecorderBody(rec) {
  if (!rec?.on) return null
  const ring = { seconds: Number(rec.seconds) }
  if (Number(rec.afterS) > 0) ring.afterS = Number(rec.afterS)
  return { ring, triggers: (rec.triggers || []).map(pktTriggerBody), seconds: Number(rec.waitS) }
}

// pktTriggerText says a trigger in words: "MySQL error 1045", "a TCP reset".
export function pktTriggerText(t) {
  if (!t) return ''
  const proto = PROTO_LABEL[String(t.proto || '').toLowerCase()] || t.proto || ''
  switch (t.kind) {
    case 'error': {
      const what = [t.code, t.class].filter(Boolean).join(' / ')
      return `${proto ? `${proto} ` : 'any '}error${what ? ` ${what}` : ''}`
    }
    case 'tcp':
      if (t.event === 'reset') return 'a TCP reset'
      if (t.event === 'refused') return 'a refused connection'
      return `${t.perSecond || '?'} TCP retransmissions in one second`
    case 'slow':
      return `${proto || 'an'}${t.op ? ` ${t.op}` : ''} answer slower than ${t.thresholdMs} ms`
    case 'text':
      return `a frame matching ${t.filter}`
    case 'log':
      return `a server log line matching ${t.pattern || '?'}`
    case 'queryrun':
      return 'a Query Runner run'
    default:
      return t.kind || '?'
  }
}

// pktTriggersText is the list in one line: "MySQL error 1045 or a TCP reset".
export const pktTriggersText = (ts) => (ts || []).map(pktTriggerText).join(' or ')

// pktNeedsDecode says whether any trigger reads a decoded message (an error, a slow
// answer, a filter): those cannot fire on what TLS hides, and the form says so.
export const pktNeedsDecode = (ts) => (ts || []).some((t) => t.kind === 'error' || t.kind === 'text' || t.kind === 'slow')
