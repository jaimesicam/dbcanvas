import React from 'react'
import { createRoot } from 'react-dom/client'
// The interface's typefaces, self-hosted: Vite copies the .woff2 files into dist, which the
// Go binary embeds, so they render in labs with no route out. Geist for the interface,
// Geist Mono for data, code and terminals. SIL OFL 1.1 with no Reserved Font Name — see
// THIRD_PARTY_NOTICES.md before adding another.
import '@fontsource-variable/geist/wght.css'
import '@fontsource-variable/geist-mono/wght.css'
import './index.css'
import { ThemeProvider } from './theme/ThemeProvider.jsx'
import { AuthProvider } from './auth/AuthProvider.jsx'
import { GuestGate } from './auth/GuestScreens.jsx'
import { installGuestTransport, isGuestMode } from './lib/guest.js'
import { installFreshApiTransport } from './lib/freshApi.js'
import Root from './Root.jsx'

// Before anything fetches: API answers come from the server, never the HTTP cache
// (lib/freshApi.js). Installed first, so the guest transport wraps it.
installFreshApiTransport()

// A tab on /join/<token> is a shared-session guest's: every API call it makes is
// marked as a guest's before anything renders (lib/guest.js), and the join screens
// come before the app.
const guest = isGuestMode()
if (guest) installGuestTransport()

createRoot(document.getElementById('root')).render(
  <React.StrictMode>
    <ThemeProvider>
      {guest ? (
        <GuestGate />
      ) : (
        <AuthProvider>
          <Root />
        </AuthProvider>
      )}
    </ThemeProvider>
  </React.StrictMode>,
)
