import { createElement, useSyncExternalStore } from 'react'

// time.js — one rule for every time the app shows: in the zone the account chose (Settings ›
// Appearance › Times: Local, the default, or UTC), with the other one on hover. A time on a
// screen gets compared with a server log, an incident report or a colleague's clock, so
// whichever zone is shown, the hover answers "and in UTC?" (or, set to UTC, "and here?").
//
// The choice lives here, module-wide, rather than in each component: the formatters are plain
// functions called from table cells, chart axes and log lines, far from any React context.
// SettingsProvider sets it from the account; useTimeZone re-renders a component when it changes.

let mode = 'local' // 'local' | 'utc'
const subs = new Set()
export function setTimeZoneMode(m) {
  const next = m === 'utc' ? 'utc' : 'local'
  if (next === mode) return
  mode = next
  for (const f of subs) f()
}
export const timeZoneMode = () => mode
const subscribe = (f) => { subs.add(f); return () => subs.delete(f) }
// useTimeZone is the current mode, re-rendering the caller when the setting changes.
export const useTimeZone = () => useSyncExternalStore(subscribe, timeZoneMode, timeZoneMode)

const pad = (n, w = 2) => String(n).padStart(w, '0')
export const MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec']

// toDate takes what the app has — a Date, epoch milliseconds, or an ISO string — to a Date, or
// null when there is nothing to show.
export function toDate(v) {
  if (v == null || v === '' || v === 0) return null
  const d = v instanceof Date ? v : new Date(v)
  return Number.isNaN(d.getTime()) ? null : d
}

// parts is a date's fields in the given zone.
export function parts(d, z = mode) {
  const u = z === 'utc'
  return {
    y: u ? d.getUTCFullYear() : d.getFullYear(), mo: u ? d.getUTCMonth() : d.getMonth(), d: u ? d.getUTCDate() : d.getDate(),
    h: u ? d.getUTCHours() : d.getHours(), mi: u ? d.getUTCMinutes() : d.getMinutes(), s: u ? d.getUTCSeconds() : d.getSeconds(),
  }
}

// The formats. ISO-shaped dates (2026-11-27) are unambiguous in every locale; the short date
// spells the month for the same reason (08-09 is two different days to two halves of the world).
// In UTC every one says so, because a bare "14:05" is read as local time.
const suffix = (z) => (z === 'utc' ? ' UTC' : '')
export function fmtDateTime(v, { seconds = true, z = mode } = {}) {
  const d = toDate(v)
  if (!d) return '—'
  const p = parts(d, z)
  return `${p.y}-${pad(p.mo + 1)}-${pad(p.d)} ${pad(p.h)}:${pad(p.mi)}${seconds ? `:${pad(p.s)}` : ''}${suffix(z)}`
}
export function fmtTime(v, { seconds = true, z = mode } = {}) {
  const d = toDate(v)
  if (!d) return '—'
  const p = parts(d, z)
  return `${pad(p.h)}:${pad(p.mi)}${seconds ? `:${pad(p.s)}` : ''}${suffix(z)}`
}
export function fmtDate(v, { year = true, z = mode } = {}) {
  const d = toDate(v)
  if (!d) return '—'
  const p = parts(d, z)
  return year ? `${p.d} ${MONTHS[p.mo]} ${p.y}` : `${p.d} ${MONTHS[p.mo]}`
}
// fmtShort is a day and a time without the year: "27 Nov 14:05".
export function fmtShort(v, { seconds = false, z = mode } = {}) {
  const d = toDate(v)
  if (!d) return '—'
  const p = parts(d, z)
  return `${p.d} ${MONTHS[p.mo]} ${pad(p.h)}:${pad(p.mi)}${seconds ? `:${pad(p.s)}` : ''}${suffix(z)}`
}

// zoneWord names the zone the page shows, as it was at a time: "UTC", or "your time, UTC+08:00".
export const zoneWord = (at = Date.now()) => {
  if (mode === 'utc') return 'UTC'
  const m = -new Date(at).getTimezoneOffset()
  const two = (n) => pad(Math.floor(n))
  return `your time, UTC${m < 0 ? '−' : '+'}${two(Math.abs(m) / 60)}:${two(Math.abs(m) % 60)}`
}

// near is the date a day and month without a year stand for: the one closest to now.
function near(day, hms, now) {
  const y = new Date(now).getUTCFullYear()
  const all = [y - 1, y, y + 1].map((n) => new Date(`${n}-${pad(MONTHS.indexOf(day.slice(-3)) + 1)}-${pad(parseInt(day, 10))}T${hms}Z`)).filter((d) => !Number.isNaN(d.getTime()))
  return all.sort((a, b) => Math.abs(a - now) - Math.abs(b - now))[0]
}

// inZone is a sentence from the server with its UTC times ("14:05 UTC", "24 Dec 14:05:00 UTC",
// "2026-12-23T14:05:00Z") in the zone the page shows. A time without a date or a year is taken
// near now, which a caller whose times are older gives.
export function inZone(text, now = Date.now()) {
  if (mode === 'utc' || !text) return text
  return String(text).replace(/\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?Z/g, (t) => fmtDateTime(t)).replace(/(\d{4}-\d\d-\d\d |\d\d? (?:Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec) )?(\d\d:\d\d)(:\d\d)? UTC/g, (all, day, hm, s) => {
    if (day && !/^\d{4}/.test(day)) {
      const n = near(day.trim(), `${hm}${s || ':00'}`, now)
      return n ? `${pad(parts(n).d)} ${MONTHS[parts(n).mo]} ${fmtTime(n, { seconds: !!s })}` : all
    }
    const d = new Date(`${day ? day.trim() : new Date(now).toISOString().slice(0, 10)}T${hm}${s || ':00'}Z`)
    return Number.isNaN(d.getTime()) ? all : (day ? fmtDateTime : fmtTime)(d, { seconds: !!s })
  })
}

// timeHover is what a time says on hover: the other zone, in full.
export function timeHover(v) {
  const d = toDate(v)
  if (!d) return undefined
  return mode === 'utc' ? `${fmtDateTime(d, { z: 'local' })} local` : fmtDateTime(d, { z: 'utc' })
}

// Time is a time on screen: <time datetime> with the shown zone's text and the other zone as
// its title. format picks the text (dateTime, time, date, short), or relative ("12m ago"), which
// still hovers the exact time.
export function Time({ at, format = 'dateTime', seconds, className, relative }) {
  useTimeZone()
  const d = toDate(at)
  if (!d) return createElement('span', { className }, '—')
  const text = relative ? relativeText(d)
    : format === 'time' ? fmtTime(d, { seconds })
      : format === 'date' ? fmtDate(d)
        : format === 'short' ? fmtShort(d)
          : fmtDateTime(d, { seconds })
  const title = relative ? `${fmtDateTime(d)}${mode === 'utc' ? '' : ` · ${fmtDateTime(d, { z: 'utc' })}`}` : timeHover(d)
  return createElement('time', { dateTime: d.toISOString(), title, className }, text)
}

// relativeText is a compact "how long ago": 12s, 5m, 3h, 2d.
export function relativeText(v) {
  const d = toDate(v)
  if (!d) return ''
  const s = Math.max(0, Math.floor((Date.now() - d.getTime()) / 1000))
  if (s < 60) return `${s}s ago`
  const m = Math.floor(s / 60)
  if (m < 60) return `${m}m ago`
  const h = Math.floor(m / 60)
  if (h < 24) return `${h}h ago`
  return `${Math.floor(h / 24)}d ago`
}
