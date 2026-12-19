import { useEffect, useState } from 'react'
import { Button, Badge, Field, inputCls } from '../ui.jsx'
import { pktApi } from '../../lib/pktApi.js'
import { PKT_PREP_DEFAULT_USER, PKT_PREP_STATE, pktPrepBody, pktPrepNeeded, pktPrepSummary } from '../../lib/pktPrepare.js'

// PrepareBlock sits under the path of a recipe whose action logs in through a directory or
// with Kerberos (spec 7.5). A fresh stack has no directory user and no database account
// mapped to one, so the login cannot pass; the block says what the path lacks, and Create
// makes the user and its account (pktprepare.go). The password the server generates is
// shown here once and handed to the action (onPrepared); it is not kept anywhere else, and
// it is gone from the block when the path or recipe changes. Remove what Packets created
// removes only what carries Packets' label.
//
// result/password are props for the smoke test; the page leaves them unset.
export function PrepareBlock({ plan, recipe, onPrepared, disabled = false, result: initial = null, password: initialPw = '' }) {
  const [user, setUser] = useState(PKT_PREP_DEFAULT_USER)
  const [res, setRes] = useState(initial)
  const [pw, setPw] = useState(initialPw)
  const [busy, setBusy] = useState('')
  const [err, setErr] = useState('')
  const need = pktPrepNeeded(recipe)
  const key = plan ? `${plan.stackId}:${plan.from}:${plan.to}:${recipe?.file || ''}` : ''

  const call = async (what) => {
    const body = pktPrepBody(plan, recipe, user, what === 'create')
    if (!body) return
    setErr(''); setBusy(what)
    try {
      const r = what === 'cleanup' ? await pktApi.prepareCleanup(body) : await pktApi.prepare(body)
      // The password is taken off the answer at once: the block keeps it to show it once.
      const secret = r?.password || ''
      if (r) delete r.password
      setRes(r)
      if (what === 'cleanup') setPw('')
      if (secret) { setPw(secret); onPrepared?.({ user: r.loginUser || r.user, password: secret }) }
      // A user that is ready (made earlier, or by hand) is the one the action logs in as.
      else if (what !== 'cleanup' && r?.ready) onPrepared?.({ user: r.loginUser || r.user, password: '' })
    } catch (e) { setErr(e.message) } finally { setBusy('') }
  }

  // A new path or recipe: forget the last answer and its password, and check again.
  useEffect(() => {
    if (initial) return
    setRes(null); setPw('')
    if (need && plan) call('check')
  }, [key]) // eslint-disable-line react-hooks/exhaustive-deps

  if (!need || !plan) return null
  const sum = pktPrepSummary(res)
  const removable = res?.removable || []
  return (
    <fieldset disabled={disabled || !!busy} className="space-y-2 rounded-lg border bg-bg p-3" aria-busy={!!busy}>
      <legend className="px-1 text-xs font-semibold">Prepare the login</legend>
      <p className="text-[11px] text-muted">
        {recipe?.action?.auth === 'kerberos'
          ? 'A Kerberos login needs a principal in the Samba AD DC, the database account named after it, the server\u2019s keytab and a client that can kinit.'
          : 'A directory login needs a user in the directory the server asks and the database account mapped to it.'}
        {' '}Only the nodes of this path are checked or changed; what Packets creates is labelled as such.
      </p>
      <div className="flex flex-wrap items-end gap-2">
        <Field label="Directory user">
          <input className={`${inputCls} w-40`} value={user} autoComplete="off" onChange={(e) => setUser(e.target.value)} />
        </Field>
        <Button type="button" size="sm" variant="subtle" onClick={() => call('check')} disabled={!!busy}>
          {busy === 'check' ? 'Checking…' : 'Check again'}
        </Button>
      </div>
      {!res && busy === 'check' && <div className="h-10 animate-pulse rounded-md bg-surface2" />}
      {res && (
        <div className="space-y-1.5 text-[11px]" aria-live="polite">
          <p className={`text-xs font-medium ${sum.tone === 'danger' ? 'text-danger' : sum.tone === 'success' ? 'text-success' : 'text-warning'}`}>
            {sum.headline}
            {sum.create && <> — <Button type="button" size="sm" variant="primary" onClick={() => call('create')} disabled={!!busy}>
              {busy === 'create' ? 'Creating…' : sum.create}
            </Button></>}
          </p>
          <ul className="space-y-1">
            {(res.items || []).map((it, i) => {
              const [text, tone] = PKT_PREP_STATE[it.state] || [it.state, 'muted']
              return (
                <li key={`${it.id}:${i}`} className="rounded-md border bg-surface px-2 py-1">
                  <Badge tone={tone}>{text}</Badge>{' '}
                  <span className="font-medium">{it.what}</span>
                  {it.node && <span className="text-muted"> on {it.node}</span>}
                  {it.byPackets && <span className="ml-1 text-muted">· made by Packets</span>}
                  {it.note && <span className="block text-muted">{it.note}</span>}
                </li>
              )
            })}
          </ul>
          {(res.notes || []).map((n, i) => <p key={i} className="text-muted">{n}</p>)}
          {pw && (
            <div role="status" className="rounded-md border border-primary/40 bg-primary/5 px-2 py-1.5">
              <span className="font-medium">Password of {res.user}, shown once:</span>{' '}
              <code className="select-all rounded bg-surface2 px-1 font-mono">{pw}</code>
              <span className="block text-muted">It is in the action&apos;s password field for this run; DBCanvas keeps it nowhere. Create again sets a new one.</span>
            </div>
          )}
          {removable.length > 0 && (
            <div className="flex flex-wrap items-center gap-2">
              <Button type="button" size="sm" variant="subtle" onClick={() => call('cleanup')} disabled={!!busy}>
                {busy === 'cleanup' ? 'Removing…' : 'Remove what Packets created'}
              </Button>
              <span className="text-muted">{removable.join('; ')}</span>
            </div>
          )}
        </div>
      )}
      {err && <p role="alert" className="text-xs text-danger"><span aria-hidden="true">✕ </span>{err}</p>}
    </fieldset>
  )
}
