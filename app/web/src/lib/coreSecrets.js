// coreSecrets.js — masked values with a Reveal ref (spec section 12; corereaders_secrets.go).
//
// A reader run by DBCanvas writes a masked value as "******** (set, 8 bytes, ref s3)": the ref is
// what POST …/readers/{rid}/reveal {field: "s3"} answers the value of, to an admin, once, audited.
// A run by hand writes "******** (set, 8 bytes)" and has nothing to reveal.

export const MASK_REF = /\*{8} \(set, (\d+) bytes, ref (s\d+)\)/g

// splitMasked: text → [{text} | {bytes, ref}] in order.
export function splitMasked(text) {
  const s = String(text ?? '')
  const out = []
  let last = 0
  for (const m of s.matchAll(MASK_REF)) {
    if (m.index > last) out.push({ text: s.slice(last, m.index) })
    out.push({ bytes: Number(m[1]), ref: m[2] })
    last = m.index + m[0].length
  }
  if (last < s.length) out.push({ text: s.slice(last) })
  return out
}

export const hasMaskRef = (text) => typeof text === 'string' && text.includes(', ref s') && splitMasked(text).some((p) => p.ref)

// stripRefs: the masked text without its refs, for anything copied or sent away.
export const stripRefs = (text) => (typeof text === 'string' ? text.replace(MASK_REF, '******** (set, $1 bytes)') : text)

// REVEAL_SECONDS: how long a revealed value stays on screen (the server says showS too).
export const REVEAL_SECONDS = 30
