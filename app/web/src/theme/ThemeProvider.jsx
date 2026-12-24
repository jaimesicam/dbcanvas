import { createContext, useContext, useEffect, useState } from 'react'

// Appearance is one theme, Canvas, in a light and a dark mode (index.css).
// The choice is Light, Dark or System; System follows the
// operating system's setting and changes with it. data-theme on <html> is always the
// resolved mode, "light" or "dark", so the stylesheet has exactly two palettes to know.

export const THEMES = [
  { id: 'system', label: 'System', swatch: 'linear-gradient(135deg, #F4F4F8 50%, #08080D 50%)' },
  { id: 'light', label: 'Light', swatch: '#F4F4F8' },
  { id: 'dark', label: 'Dark', swatch: '#08080D' },
]
// Mirrored in app/settings.go (defaultTheme).
export const DEFAULT_THEME = 'system'

// themeId takes any stored value — including the eight themes before Canvas — to one of
// the three, so an account or a browser that chose one keeps the nearest mode rather than
// falling back to the default. Mirrored in app/settings.go (normalizeTheme).
const OLD_LIGHT = new Set(['glass-light', 'solarized'])
const OLD_DARK = new Set(['glass-dark', 'midnight', 'synthwave', 'forest'])
export function themeId(v) {
  if (THEMES.some((t) => t.id === v)) return v
  if (OLD_LIGHT.has(v)) return 'light'
  if (OLD_DARK.has(v)) return 'dark'
  return DEFAULT_THEME
}

// resolveTheme is the mode a choice shows: System asks the browser.
export function resolveTheme(id, prefersDark) {
  if (id === 'system') return prefersDark ? 'dark' : 'light'
  return id === 'light' ? 'light' : 'dark'
}

const THEME_KEY = 'dbcanvas-theme'
const ThemeContext = createContext(null)

const darkQuery = () => (typeof matchMedia === 'function' ? matchMedia('(prefers-color-scheme: dark)') : null)

// The choice is mirrored to localStorage as well as to the account (see SettingsProvider):
// the account copy follows you to another browser, and this one paints the login screen
// before there IS an account to ask, which stops a flash of the wrong mode on every load.
function storedTheme() {
  try {
    return themeId(localStorage.getItem(THEME_KEY))
  } catch {
    return DEFAULT_THEME
  }
}

export function ThemeProvider({ children }) {
  const [theme, setThemeRaw] = useState(storedTheme)
  const [prefersDark, setPrefersDark] = useState(() => darkQuery()?.matches ?? true)
  const setTheme = (v) => setThemeRaw(themeId(v))

  useEffect(() => {
    const q = darkQuery()
    if (!q) return
    const on = (e) => setPrefersDark(e.matches)
    q.addEventListener('change', on)
    return () => q.removeEventListener('change', on)
  }, [])

  const mode = resolveTheme(theme, prefersDark)
  useEffect(() => {
    document.documentElement.setAttribute('data-theme', mode)
    // A stored Look from before Canvas: nothing reads it now.
    document.documentElement.removeAttribute('data-look')
  }, [mode])
  useEffect(() => {
    try {
      localStorage.setItem(THEME_KEY, theme)
      localStorage.removeItem('dbcanvas-look')
    } catch {
      // ignore storage failures (private mode, etc.)
    }
  }, [theme])

  return (
    <ThemeContext.Provider value={{ theme, setTheme, mode, themes: THEMES }}>
      {children}
    </ThemeContext.Provider>
  )
}

// useThemeMode is the resolved mode, "light" or "dark", and dark outside the provider (a render
// check), where nothing has said otherwise.
export function useThemeMode() {
  return useContext(ThemeContext)?.mode || 'dark'
}

export function useTheme() {
  const ctx = useContext(ThemeContext)
  if (!ctx) throw new Error('useTheme must be used within ThemeProvider')
  return ctx
}
