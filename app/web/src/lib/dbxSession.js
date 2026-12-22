// dbxSession.js — the connection a query tab holds, opened by whatever runs in the tab first: Run,
// Repeat, Try it, a plan. One place decides when the tab's session still fits it, so that nothing
// in the tab runs as another account, or on a connection of its own, without saying so.
import { dbxApi } from './dbxApi.js'

// fits says why a session no longer belongs to its tab, '' when it does. PostgreSQL's connection is
// in one database, so another database is another session.
export function misfit(s, t) {
  if (s.connectionId !== t.connectionId) return 'moved'
  if (!!s.unlocked !== !!t.armed) return 'writes were armed or disarmed'
  if ((s.runAs || '') !== (t.runAs || '')) return 'the tab changed account'
  if (s.engine === 'postgres' && t.database && s.database !== t.database) return `the tab moved to database ${t.database}`
  return ''
}

// tabSession resolves to { session }, { error }, or {} where the connection holds none.
export async function tabSession(t, patch, api = dbxApi) {
  if (!t.runAs && t.sessionOff && t.sessionOffFor === t.connectionId) return {}
  const s = t.session
  if (s) {
    const why = misfit(s, t)
    if (!why) return { session: s }
    // A session is never replaced without a word: the bar says why this one was.
    if (why !== 'moved') patch({ sessionEnded: `${why}${s.tx && s.tx.state !== 'none' ? ', and its open transaction was rolled back' : ''}` })
    api.sessionClose(s.id).catch(() => {})
  }
  const d = await api.sessionOpen({ connectionId: t.connectionId, database: t.database, allowWrites: !!t.armed, runAs: t.runAs })
  // Never fall back to a run without a session: it would run as the usual account.
  if (d.unavailable && t.runAs) return { error: { message: d.unavailable, display: `Not run as ${t.runAs}: ${d.unavailable}` } }
  if (d.unavailable) { patch({ session: null, sessionOff: d.unavailable, sessionOffFor: t.connectionId }); return {} }
  if (d.error) return { error: d.error }
  patch({ session: d.session, sessionOff: '' })
  return { session: d.session }
}
