import { createContext, useCallback, useContext, useEffect, useState } from 'react'
import { api } from '../lib/api.js'
import { useTheme, DEFAULT_THEME } from '../theme/ThemeProvider.jsx'
import { setTimeZoneMode } from '../lib/time.js'

// Per-user UI preferences, stored server-side (see app/settings.go) so they follow the account
// rather than the browser. Mounted inside App — i.e. only once authenticated.
//
// Appearance (the theme: Light, Dark or System): the account's copy is the source of truth. It
// is applied on load, and every change (Settings page or the topbar picker) is saved back, so the choice
// survives a new browser. ThemeProvider's localStorage copies stay as the pre-load/offline
// fallback, which is what paints the login screen and avoids a flash before this fetch lands.

const DEFAULTS = {
  theme: DEFAULT_THEME,
  deploymentBackend: 'docker', nodeLibrary: 'docked', tooltips: 'on',
  // Boards may be kept unless the account says otherwise (app/scratchboard.go); only pinned ones are.
  scratchboard: 'on',
  // Times are shown in local time unless the account chose UTC (lib/time.js).
  timeZone: 'local',
  // The terminal follows the theme unless the account keeps it dark (lib/terminalTheme.js).
  terminalTheme: 'follow',
}
// The system settings (app/syssettings.go). Kept here so the one fetch
// serves both the settings page and the designer, which needs the upload
// ceiling to refuse an over-size drop before sending it. Mirror of
// defaultSystemSettings() — the server's value wins as soon as it lands.
// sshForwarding and experimental are env-derived and read-only
// (SSH_FORWARDING_HOST, EXPERIMENTAL, under env: in config.yaml); both off until the server says otherwise, so
// the designer never offers a tunnel command the installation cannot produce, and a
// feature that is not ready never flashes into a menu before the fetch lands.
const SYSTEM_DEFAULTS = {
  maxUploadBytes: 4 * 1024 * 1024 * 1024, maxTokenDays: 90,
  sshForwarding: { enabled: false }, experimental: false,
  // EOL (app/eol.go): end-of-life releases — CentOS 7, PMM 2 — stay out of every
  // picker until the server says this installation offers them.
  eol: false,
  // Off until the server says otherwise, so a page rendered before the settings
  // land never offers to write to a PMM database.
  internalWrites: false,
  // Shared sessions (app/share.go): off until the owner turns them on.
  allowGuestSessions: false, maxGuestMinutes: 120, sessionRetentionDays: 90, recordingRetentionDays: 30, publicUrl: '',
  // The memory of core dump analysis clients in GB (app/corememory.go); 0 = automatic.
  coreClientMemoryGB: 0,
}
// Exported for the render checks, which need to mount a component under a chosen
// preference — `tooltips: 'off'` is only observable through the context, and the
// provider itself fetches. Application code uses useSettings().
export const SettingsCtx = createContext(null)

export function SettingsProvider({ children }) {
  const { theme, setTheme } = useTheme()
  const [settings, setSettings] = useState(DEFAULTS)
  const [system, setSystem] = useState(SYSTEM_DEFAULTS)
  const [loaded, setLoaded] = useState(false)

  useEffect(() => {
    let stale = false
    api.settings()
      .then((s) => {
        if (stale) return
        setSettings(s)
        if (s.theme && s.theme !== theme) setTheme(s.theme)
      })
      .catch(() => { /* keep defaults; the settings page will surface save errors */ })
      .finally(() => { if (!stale) setLoaded(true) })
    api.systemSettings()
      .then((s) => { if (!stale) setSystem(s) })
      .catch(() => { /* keep the mirrored defaults */ })
    return () => { stale = true }
    // Runs once on mount: `theme` is only the pre-load fallbacks to compare against.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  // save applies a patch optimistically (the UI reacts at once) and persists it. On failure the
  // previous settings are restored and the error is re-thrown for the caller to display.
  const save = useCallback(async (patch) => {
    const prev = settings
    const next = { ...settings, ...patch }
    setSettings(next)
    if (next.theme !== prev.theme) setTheme(next.theme)
    try {
      setSettings(await api.saveSettings(next))
    } catch (e) {
      setSettings(prev)
      if (prev.theme !== next.theme) setTheme(prev.theme)
      throw e
    }
  }, [settings, setTheme])

  // saveSystem persists a system-settings patch. Unlike save() it is NOT optimistic:
  // the server may refuse a value, and briefly showing a limit that it never accepted
  // would be worse than a short wait.
  const saveSystem = useCallback(async (patch) => {
    setSystem(await api.saveSystemSettings({ ...system, ...patch }))
  }, [system])

  // The zone every time is shown in follows the account's choice (lib/time.js).
  useEffect(() => { setTimeZoneMode(settings.timeZone) }, [settings.timeZone])

  return (
    <SettingsCtx.Provider value={{ settings, save, system, saveSystem, loaded }}>
      {children}
    </SettingsCtx.Provider>
  )
}

// useSettings is safe outside the provider (returns the defaults and a no-op save), so
// components that may render before/without it don't need a guard.
export function useSettings() {
  return useContext(SettingsCtx) ?? {
    settings: DEFAULTS, save: async () => {},
    system: SYSTEM_DEFAULTS, saveSystem: async () => {},
    loaded: false,
  }
}
