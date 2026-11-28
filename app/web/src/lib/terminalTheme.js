import { useThemeMode } from '../theme/ThemeProvider.jsx'
import { useSettings } from '../settings/SettingsProvider.jsx'

// terminalTheme.js — the terminal's colours. By default a terminal follows the app's theme: a
// light terminal in Light, a dark one in Dark (System follows the OS). The "Terminal" preference
// (Settings › Preferences) can keep it dark in either.
//
// Each mode has its own 16 ANSI colours, because xterm's built-in set is tuned for a dark
// background: on white its yellow and white vanish and its bright colours go faint, which is
// exactly what `journalctl` warnings, `systemctl status` and `ls --color` use. The light set is
// darkened (white is a mid grey, yellow a deep amber); minimumContrastRatio then lifts whatever a
// program sends outside the 16 (256-colour or true-colour text) to a readable contrast.

// TERMINAL_MODES are the preference's values (app/settings.go TerminalTheme*).
export const TERMINAL_MODES = [
  { id: 'follow', label: 'Follow the theme', hint: 'Light in Light, dark in Dark. System follows your computer.' },
  { id: 'dark', label: 'Always dark', hint: 'A dark terminal whatever the rest of DBCanvas looks like.' },
]

export const XTERM_DARK = {
  background: '#0e1117', foreground: '#e6eaf2', cursor: '#8b78ff', cursorAccent: '#0e1117',
  selectionBackground: '#8b78ff55',
  black: '#484f58', red: '#ff7b72', green: '#3fb950', yellow: '#d29922',
  blue: '#58a6ff', magenta: '#bc8cff', cyan: '#39c5cf', white: '#b1bac4',
  brightBlack: '#6e7681', brightRed: '#ffa198', brightGreen: '#56d364', brightYellow: '#e3b341',
  brightBlue: '#79c0ff', brightMagenta: '#d2a8ff', brightCyan: '#56d4dd', brightWhite: '#ffffff',
}

export const XTERM_LIGHT = {
  background: '#ffffff', foreground: '#16151d', cursor: '#5b3df5', cursorAccent: '#ffffff',
  selectionBackground: '#5b3df533',
  black: '#24292f', red: '#cf222e', green: '#116329', yellow: '#7d4e00',
  blue: '#0969da', magenta: '#8250df', cyan: '#1b7c83', white: '#5e5b6e',
  brightBlack: '#57606a', brightRed: '#a40e26', brightGreen: '#1a7f37', brightYellow: '#633c01',
  brightBlue: '#0550ae', brightMagenta: '#6639ba', brightCyan: '#0e6d75', brightWhite: '#6e7781',
}

// terminalIsDark is whether terminals draw dark, for an app mode and the preference.
export const terminalIsDark = (mode, pref) => pref === 'dark' || mode !== 'light'

// xtermOptions are the colour options a terminal takes in that case.
export const xtermOptions = (dark) => (dark
  ? { theme: XTERM_DARK, minimumContrastRatio: 1 }
  : { theme: XTERM_LIGHT, minimumContrastRatio: 4.5 })

// useTerminalDark is terminalIsDark for this browser now.
export function useTerminalDark() {
  const mode = useThemeMode()
  const { settings } = useSettings()
  return terminalIsDark(mode, settings?.terminalTheme)
}

// contrast is the WCAG contrast ratio of two #rrggbb colours (for the palette's own check).
export function contrast(a, b) {
  const lum = (hex) => {
    const c = [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16) / 255)
      .map((v) => (v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4))
    return 0.2126 * c[0] + 0.7152 * c[1] + 0.0722 * c[2]
  }
  const [x, y] = [lum(a), lum(b)].sort((p, q) => q - p)
  return (x + 0.05) / (y + 0.05)
}
