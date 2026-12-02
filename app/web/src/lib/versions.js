// versions.js — comparing the version strings the designer's forms and its drag-to-connect rules
// both check (lib/connections.js), so the two cannot disagree about what a version allows.

// cmpDottedVersions orders two dotted numeric versions the way compareVersions does in
// app/version.go: segment by segment as integers, a missing segment counting as zero, any
// non-numeric suffix ignored. String comparison is not good enough for the job it is used for
// here — "3.10.0" < "3.2.0" lexically, which would hide a feature from the release that has it.
export function cmpDottedVersions(a, b) {
  const seg = (v, i) => parseInt(String(v).split('.')[i] ?? '0', 10) || 0
  const n = Math.max(String(a).split('.').length, String(b).split('.').length)
  for (let i = 0; i < n; i++) {
    const d = seg(a, i) - seg(b, i)
    if (d !== 0) return d < 0 ? -1 : 1
  }
  return 0
}

// verFields splits "8.4.11-11" into [8, 4, 11, 11], stopping at the first part that is not a number.
export const verFields = (v) => {
  const out = []
  for (const f of String(v || '').split(/[.-]/)) {
    if (!/^\d+$/.test(f)) break
    out.push(Number(f))
  }
  return out
}

// verAtLeast reports whether version v is min or newer, field by field.
export const verAtLeast = (v, min) => {
  const got = verFields(v); const want = verFields(min)
  for (let i = 0; i < want.length; i++) {
    if (i >= got.length) return false
    if (got[i] !== want[i]) return got[i] > want[i]
  }
  return true
}

// psOidcMin is the first Percona Server (and PXC) build of a series with the auth_openid_connect
// plugin, or null for a series without it. Mirrors mysqlOIDCMinFor (app/mysqloidc.go): a series
// newer than 9.7 inherits it.
export const psOidcMin = (major) => {
  const [a, b] = verFields(major)
  if (a === 8 && b === 4) return '8.4.11-11'
  if (a === 9 && b === 7) return '9.7.2-2'
  return a > 9 || (a === 9 && b > 7) ? `${a}.${b}` : null
}

// The version moves turning Keycloak SSO on makes, per engine: each OIDC validator exists only
// from a given version, so the node goes onto one rather than validation rejecting it later.
// Percona Server and PXC stay on their series when it has the plugin, else go to 8.4; the minor
// goes back to "latest" either way, since a minor pinned before the plugin has no plugin.
// PostgreSQL needs 18 or later (OAuth validator modules).
export const psOidcPinPatch = (n) => ({ psMajor: psOidcMin(n.psMajor || '8.0') ? n.psMajor : '8.4', psVersion: '' })
export const pxcOidcPinPatch = (f) => ({ pxcMajor: psOidcMin(f.pxcMajor || '8.0') ? f.pxcMajor : '8.4', pxcVersion: '' })
export const pgOidcPinPatch = (n) => (Number(n.pgMajor) >= 18 ? { pgMajor: n.pgMajor, pgVersion: '' } : { pgMajor: '18', pgVersion: '' })
