import { useState } from 'react'
import { useAuth } from '../auth/AuthProvider.jsx'
import { api } from '../lib/api.js'
import { Button } from '../components/ui.jsx'
import { Icon } from '../components/Icons.jsx'
import { Avatar, fullName } from '../components/Avatar.jsx'
import { ProfileFields, profileComplete } from '../components/ProfileFields.jsx'
import { useRefresh } from '../lib/useRefresh.jsx'
import { fmtDate as fmtDay } from '../lib/time.js'

// Profile — everything about the signed-in person, in one place: who they are (name
// and avatar, app/profile.go), how they sign in (their password), and the API
// tokens that act as them. Settings is for how the app behaves; this is for the
// account. A shared-session guest never sees it (App.jsx's GUEST_HIDDEN): they act
// as the host, and the host's account is not theirs to change.

function Section({ title, hint, children }) {
  return (
    <div className="space-y-3 rounded-xl border bg-surface p-4">
      <div>
        <div className="text-sm font-semibold">{title}</div>
        {hint && <div className="text-xs text-muted">{hint}</div>}
      </div>
      {children}
    </div>
  )
}

function fmtDate(iso) {
  return iso ? fmtDay(iso) : ''
}

export default function Profile() {
  const { user, setUser, logout, refresh } = useAuth()
  // Refresh re-reads the profile: a name changed in another tab.
  useRefresh(() => refresh())
  const [p, setP] = useState(() => ({ firstName: user?.firstName || '', lastName: user?.lastName || '', email: user?.email || '', avatar: user?.avatar || '' }))
  const [busy, setBusy] = useState(false)
  const [msg, setMsg] = useState(null) // { tone, text }
  const dirty = p.firstName !== (user?.firstName || '') || p.lastName !== (user?.lastName || '') || p.avatar !== (user?.avatar || '') || p.email !== (user?.email || '')

  const save = async (e) => {
    e.preventDefault()
    setBusy(true); setMsg(null)
    try {
      const u = await api.updateProfile(p)
      setUser(u)
      setMsg({ tone: 'ok', text: 'Saved.' })
    } catch (x) {
      setMsg({ tone: 'err', text: x.message })
    } finally {
      setBusy(false)
    }
  }

  if (!user) return null
  return (
    <div className="max-w-2xl space-y-4">
      <div className="flex items-center gap-4 rounded-xl border bg-surface p-4">
        <Avatar avatar={user.avatar} name={fullName(user)} size={64} />
        <div className="min-w-0 flex-1">
          <div className="truncate text-lg font-semibold">{fullName(user)}</div>
          <div className="flex flex-wrap items-center gap-2 text-xs text-muted">
            <span>Signed in as <span className="font-medium text-fg">{user.username}</span></span>
            {user.email && <span>· {user.email}</span>}
            {user.createdAt && <span>· since {fmtDate(user.createdAt)}</span>}
          </div>
        </div>
        <Button variant="outline" size="sm" onClick={logout}><Icon.Logout size={15} /> Sign out</Button>
      </div>

      <Section title="Name, email and avatar" hint="What the guests of a shared session see for you, the host. Your name and email are stored encrypted.">
        <form onSubmit={save} className="space-y-3">
          <ProfileFields value={p} onChange={(v) => { setP(v); setMsg(null) }} />
          <div className="flex items-center gap-2">
            <Button type="submit" disabled={busy || !dirty || !profileComplete(p)} why={!profileComplete(p) ? 'Needs a first name, a last name and an email address.' : 'Nothing has changed.'}>{busy ? 'Saving…' : 'Save'}</Button>
            {dirty && <Button type="button" variant="ghost" onClick={() => setP({ firstName: user.firstName || '', lastName: user.lastName || '', email: user.email || '', avatar: user.avatar || '' })}>Undo changes</Button>}
            {msg && <span className={`text-xs ${msg.tone === 'ok' ? 'text-success' : 'text-danger'}`}>{msg.text}</span>}
          </div>
        </form>
      </Section>

      <Section title="API tokens" hint="Tokens let a script, or another user of this computer, use dbcanvas within the limits you give each one.">
        <Button variant="outline" size="sm" onClick={() => { location.hash = 'api' }}>
          <Icon.Code size={15} /> Manage API tokens
        </Button>
      </Section>
    </div>
  )
}
