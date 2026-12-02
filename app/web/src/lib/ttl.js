// ttl.js — a stack's lifetime (TTL), read the way the server reads it (app/stacks.go parseTTL):
// any whole number of minutes from 30m to 30d, written 90m, 6h, 1h30m, 3d or 2w. Every stack
// expires. TTL_PRESETS are the quick choices; anything else in range is a custom lifetime.

const MIN = 60e3
const HOUR = 60 * MIN
const DAY = 24 * HOUR
const WEEK = 7 * DAY

export const TTL_SHORTEST_MS = 30 * MIN
export const TTL_LONGEST_MS = 30 * DAY

export const TTL_PRESETS = ['2h', '4h', '8h', '24h', '2w', '30d']

// ttlString is a duration's canonical TTL, as the server stores it: weeks or days from two of
// them, else hours, else minutes. 24h stays 24h and 30d stays 30d.
export function ttlString(ms) {
  if (ms >= 2 * WEEK && ms % WEEK === 0) return `${ms / WEEK}w`
  if (ms >= 2 * DAY && ms % DAY === 0) return `${ms / DAY}d`
  if (ms % HOUR === 0) return `${ms / HOUR}h`
  return `${ms / MIN}m`
}

// parseTTL reads a TTL: { ms, id } with id its canonical spelling, or null when it is not one
// DBCanvas gives (out of range, not whole minutes, or not a duration).
export function parseTTL(s) {
  const t = String(s ?? '').trim().toLowerCase()
  let ms
  const dw = /^(\d+)([dw])$/.exec(t)
  if (dw) {
    ms = Number(dw[1]) * (dw[2] === 'w' ? WEEK : DAY)
  } else {
    const hm = /^(?:(\d+(?:\.\d+)?)h)?(?:(\d+(?:\.\d+)?)m)?$/.exec(t)
    if (!t || !hm || (hm[1] === undefined && hm[2] === undefined)) return null
    ms = Math.round(Number(hm[1] || 0) * HOUR + Number(hm[2] || 0) * MIN)
  }
  if (!Number.isFinite(ms) || ms < TTL_SHORTEST_MS || ms > TTL_LONGEST_MS || ms % MIN !== 0) return null
  return { ms, id: ttlString(ms) }
}

// ttlMs is a TTL's length in milliseconds, or 0 for one that is not valid.
export function ttlMs(s) {
  return parseTTL(s)?.ms || 0
}

// ttlLabel names a TTL for people: "6 hours", "90 minutes", "3 days", "2 weeks". Something that is
// not a valid TTL is shown as it is.
export function ttlLabel(s) {
  const p = parseTTL(s)
  if (!p) return String(s ?? '')
  const m = /^(\d+)([mhdw])$/.exec(p.id)
  const n = Number(m[1])
  const unit = { m: 'minute', h: 'hour', d: 'day', w: 'week' }[m[2]]
  return `${n} ${unit}${n === 1 ? '' : 's'}`
}
