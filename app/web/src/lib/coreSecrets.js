// coreSecrets.js — masked values with a Reveal ref (spec section 12; corereaders_secrets.go).
//
// A reader run by DBCanvas writes a masked value as "******** (set, 8 bytes, ref s3)": the ref is
// what POST …/readers/{rid}/reveal {field: "s3"} answers the value of, to an admin, once, audited.
// A run by hand writes "******** (set, 8 bytes)" and has nothing to reveal; so does a result read
// before Reveal existed or on another DBCanvas. Running the reader again here gives it a ref.

export const MASK_REF = /\*{8} \(set, (\d+) bytes, ref (s\d+)\)/g
// MASK_ANY: a masked value with or without its ref.
export const MASK_ANY = /\*{8} \(set, (\d+) bytes(?:, ref (s\d+))?\)/g

// splitMasked: text → [{text} | {bytes, ref}] in order; ref is '' for a mask without one.
export function splitMasked(text) {
  const s = String(text ?? '')
  const out = []
  let last = 0
  for (const m of s.matchAll(MASK_ANY)) {
    if (m.index > last) out.push({ text: s.slice(last, m.index) })
    out.push({ bytes: Number(m[1]), ref: m[2] || '', masked: true })
    last = m.index + m[0].length
  }
  if (last < s.length) out.push({ text: s.slice(last) })
  return out
}

export const hasMaskRef = (text) => typeof text === 'string' && text.includes(', ref s') && splitMasked(text).some((p) => p.ref)

// hasMaskNoRef: a masked value this DBCanvas keeps nothing for (read by hand, elsewhere, or before
// Reveal existed): the page offers to run the reader again.
export const hasMaskNoRef = (text) => typeof text === 'string' && text.includes('******** (set, ') && splitMasked(text).some((p) => p.masked && !p.ref)

// hasMask: any masked value, with a ref or without.
export const hasMask = (text) => typeof text === 'string' && text.includes('******** (set, ') && splitMasked(text).some((p) => p.masked)

// NOT_KEPT_TEXT: what the page says of a masked value it cannot reveal (no ref, or Reveal said 404).
export const NOT_KEPT_TEXT = 'Not kept on this DBCanvas: run the reader again to reveal it'

// stripRefs: the masked text without its refs, for anything copied or sent away.
export const stripRefs = (text) => (typeof text === 'string' ? text.replace(MASK_REF, '******** (set, $1 bytes)') : text)

// REVEAL_SECONDS: how long a revealed value stays on screen (the server says showS too).
export const REVEAL_SECONDS = 30
