// AccessView: accounts and roles, what was granted to each, and who may do what on one object
// (app/dexaccess.go). Password hashes are never read, so none can be shown.
//
// Takes the props every page of the Explorer gets (see ChecksPane.jsx).
import { useEffect, useMemo, useState } from 'react'
import { Icon } from '../Icons.jsx'
import { Badge, Button, EmptyState, inputCls } from '../ui.jsx'
import { request } from '../../lib/dbxApi.js'
import { PlacePicker, usePlace } from './SchemaNotes.jsx'

const base = (id) => `/api/dbexplorer/connections/${encodeURIComponent(id)}/access`
export const accessApi = {
  accounts: (id) => request('GET', base(id)),
  grants: (id, a) => request('GET', `${base(id)}/grants?${new URLSearchParams({ account: a.name, host: a.host || '' })}`),
  object: (id, p) => request('GET', `${base(id)}/object?${new URLSearchParams(p)}`),
}
const accountId = (a) => (a.host ? `${a.name}@${a.host}` : a.name)
const errText = (e) => e.display || e.message

// canSentence answers "can this account do that?" from the matrix.
export function canSentence(matrix, account, action, on) {
  const row = matrix.rows.find((r) => r.account === account)
  const act = matrix.actions.find((a) => a.id === action)
  if (!row || !act) return null
  const c = row.can[action]
  return { ...c, title: `${c.can ? (c.part ? 'In part' : 'Yes') : 'No'}: ${account}, ${act.label.toLowerCase()} on ${on}`, note: row.note || '' }
}

export function AccessView({ conn, tab, openTab }) {
  const [view, setView] = useState('accounts')
  const [data, setData] = useState(null)
  const [err, setErr] = useState('')
  const id = conn ? conn.id : ''
  useEffect(() => {
    let live = true
    setData(null); setErr('')
    if (id) {
      accessApi.accounts(id).then((d) => { if (live) { if (d.error) setErr(errText(d.error)); else setData(d) } }).catch((e) => live && setErr(e.message))
    }
    return () => { live = false }
  }, [id])

  if (!conn) return <EmptyState icon={<Icon.Users size={18} />} title="Pick a connection" text="Its accounts, their roles and what they may do." />
  const seg = (v, label) => (
    <button aria-pressed={view === v} onClick={() => setView(v)} className={`rounded px-2 py-0.5 text-xs ${view === v ? 'bg-primary/15 text-primary' : 'text-muted hover:bg-surface2'}`}>{label}</button>
  )
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex items-center gap-1 border-b px-3 py-1.5">{seg('accounts', 'Accounts')}{seg('object', 'Who can do what')}</div>
      {err && <div className="p-3 text-xs text-danger">{err}</div>}
      {!err && !data && <div role="status" className="p-3 text-xs text-muted">Loading…</div>}
      {data && view === 'accounts' && <Accounts data={data} conn={conn} tab={tab} openTab={openTab} />}
      {data && view === 'object' && <OnObject accounts={data.accounts} conn={conn} tab={tab} />}
    </div>
  )
}

export function Accounts({ data, conn, tab, openTab }) {
  const [term, setTerm] = useState('')
  const [picked, setPicked] = useState('')
  const [grants, setGrants] = useState(null)
  const list = data.accounts.filter((a) => accountId(a).toLowerCase().includes(term.trim().toLowerCase()))
  const acct = data.accounts.find((a) => accountId(a) === picked)
  useEffect(() => {
    let live = true
    setGrants(null)
    if (acct) accessApi.grants(conn.id, acct).then((d) => live && setGrants(d.error ? { error: errText(d.error) } : d)).catch((e) => live && setGrants({ error: e.message }))
    return () => { live = false }
  }, [conn.id, picked]) // eslint-disable-line react-hooks/exhaustive-deps
  return (
    <div className="flex min-h-0 flex-1">
      <div className="flex w-72 shrink-0 flex-col border-r">
        <div className="border-b p-2">
          <input aria-label="Filter accounts" value={term} onChange={(e) => setTerm(e.target.value)} placeholder="Filter accounts…" className={`${inputCls} w-full text-xs`} />
        </div>
        <div className="min-h-0 flex-1 overflow-auto p-1">
          {list.map((a) => (
            <button key={accountId(a)} onClick={() => setPicked(accountId(a))}
              className={`flex w-full items-center gap-1.5 rounded px-2 py-1 text-left text-xs ${picked === accountId(a) ? 'bg-primary/15 text-primary' : 'hover:bg-surface2'}`}>
              <span className="min-w-0 flex-1 truncate">{accountId(a)}</span>
              {!a.login && <Badge>role</Badge>}
              {a.super && <Badge tone="warning">super</Badge>}
              {a.locked && <Badge>locked</Badge>}
              {a.noPassword && <Badge tone="warning">no password</Badge>}
              {/^expired/.test(a.expiry || '') && <Badge>expired</Badge>}
            </button>
          ))}
          {!list.length && <div className="p-3 text-xs text-muted">{data.accounts.length ? 'No account matches.' : 'The server listed no accounts.'}</div>}
        </div>
      </div>
      <div className="min-h-0 min-w-0 flex-1 space-y-3 overflow-auto p-3 text-xs">
        {!acct && <RunAs held={data.held} conn={conn} tab={tab} openTab={openTab} />}
        {!acct && <div className="text-muted">Pick an account to see its roles and grants. {data.note}</div>}
        {acct && (
          <>
            <div className="text-sm font-semibold">{accountId(acct)}</div>
            <dl className="grid grid-cols-[max-content_1fr] gap-x-4 gap-y-1">
              {[['Signs in', acct.login ? (acct.locked ? 'No, it is locked' : 'Yes') : 'No, it is a role'],
                ['Checked by', acct.auth], ['Password expires', acct.expiry], ['Roles', (acct.roles || []).join(', ')],
                ...(acct.facts || []).map((f) => [f.label, f.value])].filter(([, v]) => v).map(([k, v]) => [
                <dt key={k} className="text-muted">{k}</dt>, <dd key={`${k}v`} className="break-words">{v}</dd>])}
            </dl>
            <div>
              <div className="mb-1 font-medium">Granted to it</div>
              {!grants && <div role="status" className="text-muted">Loading…</div>}
              {grants && grants.error && <div className="text-danger">{grants.error}</div>}
              {grants && grants.grants && (grants.grants.length
                ? <pre className="overflow-auto whitespace-pre-wrap rounded-md bg-surface2 p-2 font-mono text-[11px] leading-relaxed">{grants.grants.join('\n')}</pre>
                : <div className="text-muted">Nothing directly. What everyone may do still applies.</div>)}
              {grants && grants.statement && <Queries list={[grants.statement]} />}
            </div>
          </>
        )}
        <Queries list={data.statements} label="Show the queries behind the list" />
      </div>
    </div>
  )
}

// RunAs opens a query tab that connects as another account DBCanvas made on this node.
export function RunAs({ held, conn, tab, openTab }) {
  const others = (held || []).filter((h) => !h.current)
  if (!others.length) return null
  const database = tab && tab.connectionId === conn.id ? tab.database : ''
  return (
    <div className="rounded-lg border p-3">
      <div className="font-medium">Run as another account</div>
      <p className="mt-0.5 text-muted">Opens a query tab that connects as that account, to see what it sees and may do. Only accounts DBCanvas made are here: it knows no other passwords.</p>
      <div className="mt-2 flex flex-wrap gap-2">
        {others.map((h) => (
          <Button key={h.name} size="sm" variant="outline" title={`Made for ${h.what}`}
            onClick={() => openTab({ connectionId: conn.id, database, runAs: h.name, title: `${conn.label} as ${h.name}` })}>
            {h.name}<span className="font-normal text-muted">{h.what}</span>
          </Button>
        ))}
      </div>
    </div>
  )
}

function Queries({ list, label = 'Show the query' }) {
  const [open, setOpen] = useState(false)
  if (!list || !list.length) return null
  return (
    <div className="mt-1">
      <button className="text-primary hover:underline" aria-expanded={open} onClick={() => setOpen((v) => !v)}>{label}</button>
      {open && <pre className="mt-1 max-h-64 overflow-auto whitespace-pre-wrap rounded-md bg-surface2 p-2 font-mono text-[11px]">{list.join(';\n\n')}</pre>}
    </div>
  )
}

const OBJECT_WORD = { mysql: 'Table, or empty for the whole database', postgres: 'Table or view, or empty for the schema', mongodb: 'Collection', valkey: 'Key' }

function OnObject({ accounts, conn, tab }) {
  const place = usePlace(conn, tab)
  const ref = tab && tab.connectionId === conn.id && tab.object ? tab.object.ref : null
  const [name, setName] = useState(ref ? ref.name : '')
  const [state, setState] = useState(null)
  const key = conn.engine === 'valkey'
  const missing = key || conn.engine === 'mongodb' ? !name.trim() : !place.database
  const ask = async () => {
    setState({ running: true })
    const on = key ? name.trim() : [place.pg ? place.schema || 'public' : place.database, name.trim()].filter(Boolean).join('.')
    try {
      const d = await accessApi.object(conn.id, { database: place.database, schema: place.schema, name: name.trim() })
      setState(d.error ? { error: errText(d.error) } : { matrix: d, on })
    } catch (e) { setState({ error: e.message }) }
  }
  return (
    <div className="min-h-0 flex-1 overflow-auto">
      <form className="flex flex-wrap items-center gap-2 border-b px-3 py-2" onSubmit={(e) => { e.preventDefault(); if (!missing) ask() }}>
        {!key && <PlacePicker place={place} anySchema={false} />}
        <input aria-label="Object" className={`${inputCls} w-72 text-xs`} value={name} onChange={(e) => setName(e.target.value)} placeholder={OBJECT_WORD[conn.engine] || 'Object'} />
        <Button size="sm" type="submit" disabled={missing || !!(state && state.running)} why={missing ? 'Name the object first' : 'It is running'}>{state && state.running ? 'Asking…' : 'Who can?'}</Button>
      </form>
      {place.err && <div className="p-3 text-xs text-danger">{place.err}</div>}
      {state && state.error && <div className="p-3 text-xs text-danger">{state.error}</div>}
      {state && state.matrix && <Matrix matrix={state.matrix} on={state.on} first={accounts.find((a) => a.login && !a.super)} />}
    </div>
  )
}

export function Matrix({ matrix, on, first }) {
  const [account, setAccount] = useState(first ? accountId(first) : (matrix.rows[0] || {}).account || '')
  const [action, setAction] = useState((matrix.actions[0] || {}).id || '')
  const answer = useMemo(() => canSentence(matrix, account, action, on), [matrix, account, action, on])
  return (
    <div className="space-y-3 p-3 text-xs">
      <div className="flex flex-wrap items-center gap-2">
        <span>Can</span>
        <select aria-label="Account" className={`${inputCls} text-xs`} value={account} onChange={(e) => setAccount(e.target.value)}>
          {matrix.rows.map((r) => <option key={r.account}>{r.account}</option>)}
        </select>
        <select aria-label="Action" className={`${inputCls} text-xs`} value={action} onChange={(e) => setAction(e.target.value)}>
          {matrix.actions.map((a) => <option key={a.id} value={a.id}>{a.label.toLowerCase()} ({a.id})</option>)}
        </select>
        <span>on {on}?</span>
      </div>
      {answer && (
        <div className="rounded-lg border p-3">
          <div className={`text-sm font-semibold ${answer.can ? (answer.part ? 'text-warning' : 'text-success') : ''}`}>{answer.title}</div>
          <div className="mt-0.5 text-muted">{answer.why}{answer.can && answer.note ? ` ${answer.note}` : ''}</div>
        </div>
      )}
      {matrix.note && <div className="text-muted">{matrix.note}</div>}
      <div className="overflow-auto">
        <table className="w-full text-left">
          <thead><tr className="border-b text-muted"><th className="py-1 pr-3 font-medium">Account</th>{matrix.actions.map((a) => <th key={a.id} className="px-2 py-1 font-medium" title={a.id}>{a.label}</th>)}</tr></thead>
          <tbody>
            {matrix.rows.map((r) => (
              <tr key={r.account} className="border-b border-border/40">
                <td className="py-1 pr-3" title={r.note || undefined}>{r.account}{!r.login && <span className="ml-1 text-muted">role</span>}{r.note && <span className="ml-1 text-warning">*</span>}</td>
                {matrix.actions.map((a) => {
                  const c = r.can[a.id]
                  return (
                    <td key={a.id} className="px-2 py-1">
                      <button title={c.why} className={c.can ? (c.part ? 'text-warning' : 'text-success') : 'text-muted'} onClick={() => { setAccount(r.account); setAction(a.id) }}>{c.can ? (c.part ? 'part' : 'yes') : 'no'}</button>
                    </td>
                  )
                })}
              </tr>
            ))}
          </tbody>
        </table>
        {matrix.rows.some((r) => r.note) && <div className="mt-1 text-muted">* Something else decides as well: hover over the account.</div>}
      </div>
      <Queries list={matrix.statements} label="Show the queries" />
    </div>
  )
}
