import { useEffect, useMemo, useState } from 'react'
import { Button, Badge, Field, inputCls } from '../ui.jsx'
import { pktApi, pktTargetKey } from '../../lib/pktApi.js'
import { pktGroupTaps } from '../../lib/pktTaps.js'
import { pktRecipePathText } from '../../lib/pktViews.js'

// RecipePanel is the top of the A path tab (spec 7.5 and 10.2): pick a recipe (a path, an
// action and what to expect) or none, pick the two ends of the path, and Propose path asks
// the server (GET /paths) which nodes the question crosses and what each should listen
// to. The proposal fills the tap list below with each tap's role and computed filter; the
// person can still tick and untick.
//
// recipe is the chosen recipe's file name ('' for none); onPlan(plan, recipe) receives the
// proposal and the recipe in full.
export function RecipePanel({ taps, recipe, setRecipe, onPlan, disabled = false }) {
  const [list, setList] = useState(null)
  const [detail, setDetail] = useState(null)
  const [stack, setStack] = useState('')
  const [from, setFrom] = useState('')
  const [to, setTo] = useState('')
  const [plan, setPlan] = useState(null)
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')

  useEffect(() => {
    pktApi.recipes().then((l) => setList(Array.isArray(l) ? l : [])).catch(() => setList([]))
  }, [])
  useEffect(() => {
    if (!recipe) { setDetail(null); return }
    let gone = false
    pktApi.recipe(recipe).then((r) => { if (!gone) setDetail(r) }).catch((e) => { if (!gone) setErr(e.message) })
    return () => { gone = true }
  }, [recipe])

  const groups = useMemo(() => pktGroupTaps(taps), [taps])
  const g = groups.find((x) => String(x.stackId) === String(stack)) || groups[0]
  useEffect(() => { if (g && String(g.stackId) !== String(stack)) setStack(String(g.stackId)) }, [g?.stackId]) // eslint-disable-line react-hooks/exhaustive-deps

  const propose = async () => {
    if (!g || !from || !to) return
    setErr(''); setBusy(true)
    try {
      const p = await pktApi.paths(g.stackId, from, to, detail?.path?.include)
      setPlan(p)
      onPlan?.(p, detail)
    } catch (e) { setErr(e.message) } finally { setBusy(false) }
  }

  return (
    <div className="space-y-3 rounded-lg border bg-bg p-3">
      <div className="grid grid-cols-1 gap-3 lg:grid-cols-[minmax(0,1fr)_minmax(0,1.3fr)]">
        <fieldset disabled={disabled} className="min-w-0">
          <legend className="text-xs font-semibold">1 · What do you want to see?</legend>
          <p className="mb-1.5 text-[11px] text-muted">A recipe is a path, an action and what to expect. None is a path you pick yourself.</p>
          {list === null ? (
            <div className="h-16 animate-pulse rounded-lg bg-surface2" />
          ) : (
            <ul className="max-h-72 space-y-1 overflow-y-auto pr-1" aria-label="Recipes">
              <li>
                <button type="button" aria-pressed={!recipe} onClick={() => setRecipe('')}
                  className={`w-full rounded-md border px-2 py-1.5 text-left text-xs ${!recipe ? 'border-primary bg-primary/10' : 'bg-surface hover:bg-surface2'}`}>
                  <span className="block font-medium">No recipe</span>
                  <span className="block text-muted">Tick the nodes yourself, or propose a path between two of them.</span>
                </button>
              </li>
              {list.map((r) => (
                <li key={r.file}>
                  <button type="button" aria-pressed={recipe === r.file} disabled={!!r.problem}
                    onClick={() => setRecipe(r.file)} title={r.problem || r.note}
                    className={`w-full rounded-md border px-2 py-1.5 text-left text-xs disabled:opacity-60 ${recipe === r.file ? 'border-primary bg-primary/10' : 'bg-surface hover:bg-surface2'}`}>
                    <span className="flex flex-wrap items-center gap-1.5">
                      <span className="font-medium">{r.name || r.file}</span>
                      {r.disruptive && <Badge tone="warning">changes the cluster</Badge>}
                      {r.action && r.action !== 'none' && <span className="text-muted">· {r.action}</span>}
                    </span>
                    <span className="block text-muted">
                      {r.problem ? `cannot be read: ${r.problem}` : `${(r.engines || []).join(', ')} · ${pktRecipePathText(r)}`}
                    </span>
                  </button>
                </li>
              ))}
            </ul>
          )}
        </fieldset>

        <fieldset disabled={disabled} className="min-w-0 space-y-2">
          <legend className="text-xs font-semibold">2 · Path</legend>
          {detail && (
            <div className="rounded-md border bg-surface px-2 py-1.5 text-[11px]">
              <div className="font-medium">{detail.name}</div>
              <p className="text-muted">{detail.note}</p>
              {detail.path?.requires?.length > 0 && <p className="mt-0.5 text-muted">Needs a stack with: {detail.path.requires.join(', ')}.</p>}
            </div>
          )}
          {!groups.length ? (
            <p className="text-xs text-muted">No node is running.</p>
          ) : (
            <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
              <Field label="Stack">
                <select className={inputCls} value={g ? String(g.stackId) : ''}
                  onChange={(e) => { setStack(e.target.value); setFrom(''); setTo(''); setPlan(null) }}>
                  {groups.map((x) => <option key={x.stackId} value={x.stackId}>{x.stackName}</option>)}
                </select>
              </Field>
              <Field label={`From (${detail?.path?.from || 'client'})`}>
                <select className={inputCls} value={from} onChange={(e) => setFrom(e.target.value)}>
                  <option value="">Pick a node</option>
                  {(g?.nodes || []).map((t) => <option key={pktTargetKey(t)} value={t.nodeId}>{t.label || t.nodeId}</option>)}
                </select>
              </Field>
              <Field label={`To (${detail?.path?.to || 'server'})`}>
                <select className={inputCls} value={to} onChange={(e) => setTo(e.target.value)}>
                  <option value="">Pick a node</option>
                  {(g?.nodes || []).map((t) => <option key={pktTargetKey(t)} value={t.nodeId}>{t.label || t.nodeId}</option>)}
                </select>
              </Field>
            </div>
          )}
          <div className="flex flex-wrap items-center gap-2">
            <Button type="button" size="sm" variant="primary" onClick={propose} disabled={busy || !from || !to || from === to}
              why={from && from === to ? 'Pick two different nodes' : 'Pick both ends of the path'}>
              Propose path
            </Button>
            {detail?.path?.include?.length > 0 && <span className="text-[11px] text-muted">includes {detail.path.include.join(', ')}</span>}
          </div>
          {err && <p role="alert" className="text-xs text-danger"><span aria-hidden="true">✕ </span>{err}</p>}
          {plan && <PlanSummary plan={plan} />}
        </fieldset>
      </div>
    </div>
  )
}

// PlanSummary says what a proposal is: each tap with its role and why, what was left out,
// and the server's notes.
export function PlanSummary({ plan }) {
  return (
    <div className="space-y-1 text-[11px]" aria-live="polite">
      <ul className="space-y-1">
        {(plan.taps || []).map((t, i) => (
          <li key={`${t.stackId}:${t.nodeId}`} className="rounded-md border bg-surface px-2 py-1">
            <span className="font-mono text-muted">t{i + 1}</span>{' '}
            <span className="font-medium">{t.label}</span>{' '}
            <Badge tone="primary">{`${t.role}${t.alsoRoles?.length ? ` + ${t.alsoRoles.join(', ')}` : ''}`}</Badge>
            {!t.running && <span className="ml-1 text-warning">not running</span>}
            {t.why && <span className="block text-muted">{t.why}</span>}
            {t.filter && <code className="mt-0.5 block overflow-x-auto whitespace-nowrap rounded bg-surface2 px-1 font-mono text-[10px]">{t.filter}</code>}
          </li>
        ))}
      </ul>
      {(plan.left || []).length > 0 && (
        <p className="text-muted">{`Left out: ${plan.left.map((t) => `${t.label}${t.why ? ` (${t.why})` : ''}`).join('; ')}.`}</p>
      )}
      {(plan.notes || []).map((n, i) => <p key={i} className="text-warning"><span aria-hidden="true">! </span>{n}</p>)}
    </div>
  )
}

// ActionForm is the optional action of a path capture (spec 7.3): a login or a statement
// run once every tap listens, so its traffic is in the capture. The password is typed here
// for this run, sent in the start body and kept nowhere: not in the draft, not on the page
// after the capture starts. nodes are the ticked taps, [{key, label}].
export function ActionForm({ draft, setDraft, password, setPassword, confirm, setConfirm, nodes, disabled = false }) {
  const d = draft || { kind: 'none' }
  const set = (p) => setDraft({ ...d, ...p })
  const on = d.kind && d.kind !== 'none'
  const target = nodes.find((n) => n.key === d.targetKey)
  const at = nodes.find((n) => n.key === d.nodeKey)
  const want = d.kind === 'command' ? at?.label : target?.label || d.targetLabel
  return (
    <fieldset disabled={disabled} className="space-y-2 rounded-lg border bg-bg p-3">
      <legend className="px-1 text-xs font-semibold">3 · Action (optional)</legend>
      <p className="text-[11px] text-muted">Runs once every tap is listening, so its traffic is in the capture.</p>
      <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
        <Field label="Action">
          <select className={inputCls} value={d.kind || 'none'} onChange={(e) => set({ kind: e.target.value })}>
            <option value="none">None: capture what happens</option>
            <option value="login">Log in</option>
            <option value="statement">Run a statement</option>
            <option value="command">Run a command</option>
          </select>
        </Field>
        {on && (
          <Field label={d.kind === 'command' ? 'Run on' : 'From'}>
            <select className={inputCls} value={d.nodeKey || ''} onChange={(e) => set({ nodeKey: e.target.value })}>
              <option value="">Pick a tapped node</option>
              {nodes.map((n) => <option key={n.key} value={n.key}>{n.label}</option>)}
            </select>
          </Field>
        )}
        {on && d.kind !== 'command' && (
          <Field label="To">
            <select className={inputCls} value={d.targetKey || ''} onChange={(e) => set({ targetKey: e.target.value })}>
              <option value="">Pick the server or proxy</option>
              {nodes.map((n) => <option key={n.key} value={n.key}>{n.label}</option>)}
            </select>
          </Field>
        )}
      </div>
      {on && d.kind !== 'command' && (
        <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
          <Field label="As user">
            <input className={inputCls} value={d.user || ''} autoComplete="off" onChange={(e) => set({ user: e.target.value })} />
          </Field>
          <Field label="Password" hint="for this run only: never stored">
            <input type="password" className={inputCls} value={password} autoComplete="new-password"
              onChange={(e) => setPassword(e.target.value)} />
          </Field>
          <label className="flex items-end gap-2 pb-2 text-xs">
            <input type="checkbox" checked={!!d.tls} onChange={(e) => set({ tls: e.target.checked })} />
            TLS to the server
          </label>
        </div>
      )}
      {on && d.kind !== 'command' && (
        <p className="text-[11px] text-muted">
          {d.tls
            ? 'TLS on: the database side is encrypted; a directory or DNS tap still names the user and the outcome.'
            : 'TLS off: every message is readable, and a password the protocol sends as it is crosses in the clear (it is masked in every view).'}
          {d.auth ? ` Authentication: ${d.auth}.` : ''}
        </p>
      )}
      {on && d.kind === 'statement' && (
        <Field label="Statement" hint="SQL, a MongoDB command document, or one Valkey command per line">
          <textarea className={`${inputCls} min-h-16 font-mono text-xs`} value={d.statement || ''} onChange={(e) => set({ statement: e.target.value })} />
        </Field>
      )}
      {on && d.kind === 'command' && (
        <Field label="Command" hint="a shell command line on the node">
          <input className={`${inputCls} font-mono text-xs`} value={d.command || ''} onChange={(e) => set({ command: e.target.value })} />
        </Field>
      )}
      {on && (
        <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
          <Field label="Database" hint="optional">
            <input className={inputCls} value={d.database || ''} onChange={(e) => set({ database: e.target.value })} />
          </Field>
          <Field label="Stop after, ms" hint="ends the capture this long after the action">
            <input type="number" min="0" max="600000" className={inputCls} value={d.stopAfterMs || 0}
              onChange={(e) => set({ stopAfterMs: e.target.value })} />
          </Field>
          {d.disruptive && (
            <Field label={`Type ${want || 'the node\u2019s name'} to confirm`} hint="this action changes the cluster">
              <input className={inputCls} value={confirm} autoComplete="off" aria-invalid={confirm && confirm !== want ? 'true' : undefined}
                onChange={(e) => setConfirm(e.target.value)} />
            </Field>
          )}
        </div>
      )}
    </fieldset>
  )
}
