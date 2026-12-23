import { useEffect, useMemo, useRef, useState } from 'react'
import { Button, Field, inputCls } from '../../components/ui.jsx'
import { Icon } from '../../components/Icons.jsx'
import { Time } from '../../lib/time.js'
import { actionsOf, argsWrong, hidePasswords, noteDone, passAfter, previewOf, resultOf, sameAsNow, startArgs } from '../../lib/opdDo.js'
import { Menu, menuItem } from '../k8s/Menu.jsx'
import { Busy, Code, H, Say, Window, useAlive, useNow } from './doParts.jsx'

// Make it reconcile: the ways to give the operator something to do. Each shows the kubectl lines it
// is made of before it runs.
//   default    the button with its menu. Props: { ctx, label, variant, size }
//   DoDialog   one action: its fields, its lines, the confirm and the outcome.
//              Props: { ctx, action (or its id), args, title, onRan(result), onClose }

export default function DoMenu({ ctx, label = 'Make it reconcile', variant = 'outline', size = 'sm' }) {
  const button = useRef(null)
  const [at, setAt] = useState(null)
  const [data, setData] = useState(null)
  const [err, setErr] = useState('')
  const [open, setOpen] = useState(null)
  const src = ctx?.src
  const alive = useAlive()
  useEffect(() => { setData(null); setErr(''); setAt(null); setOpen(null) }, [src])
  // Read each time: a size or a version may have changed since.
  const show = () => {
    const r = button.current.getBoundingClientRect()
    setAt({ x: r.right - 320, y: r.bottom + 4 }); setErr('')
    ctx.api.actions().then((d) => { if (alive.current) setData({ src, d }) }).catch((x) => { if (alive.current) setErr(x.message) })
  }
  const opener = useRef(show)
  opener.current = show
  const add = ctx?.addCommands
  useEffect(() => (src && add ? add('do', [{ id: 'open', label: 'Debugger: make it reconcile', icon: 'Refresh', find: 'force trigger annotate scale restart backup' }], () => opener.current()) : undefined), [src, add])
  if (!src) return null
  const actions = data?.src === src ? actionsOf(data.d) : null
  return (
    <>
      <Button ref={button} size={size} variant={variant} aria-haspopup="menu" aria-expanded={!!at} onClick={show} title="Give the operator something to do now, in place of waiting for its next pass">
        {label}<Icon.Chevron size={13} />
      </Button>
      {at && (
        <Menu key={actions ? 'ready' : 'loading'} x={at.x} y={at.y} label={label} onClose={() => setAt(null)}>
          <DoItems actions={actions} err={err} onPick={(a) => { setAt(null); setOpen(a) }} />
        </Menu>
      )}
      {open && <DoDialog ctx={ctx} action={open} onClose={() => setOpen(null)} />}
    </>
  )
}

export function DoItems({ actions, err, onPick }) {
  if (err) return <div role="alert" className="px-2.5 py-1.5 text-xs text-danger">{err}</div>
  if (!actions) return <div className="px-2.5 py-1.5"><Busy>Reading the cluster…</Busy></div>
  if (!actions.length) return <div className="px-2.5 py-1.5 text-xs text-muted">Nothing can be done to this operator from here.</div>
  return actions.map((a) => (
    <button key={a.id} type="button" role="menuitem" aria-disabled={!a.can} className={`${menuItem} items-start ${a.can ? '' : 'cursor-not-allowed'}`} onClick={() => a.can && onPick(a)}>
      <span className="min-w-0 flex-1">
        <span className={`flex items-center gap-1.5 font-medium ${a.can ? '' : 'text-muted'}`}>{a.label}{a.fields.length > 0 && a.can ? '…' : ''}{a.danger && a.can && <Icon.StatusWarn size={12} className="text-warning" aria-label="disrupts the cluster" />}</span>
        <span className="block text-[11px] leading-4 text-muted">{a.can ? a.says : `Not possible: ${a.why || 'the operator does not have it'}`}</span>
      </span>
    </button>
  ))
}

export function DoDialog({ ctx, action, args: given, title, onRan, onClose }) {
  const [known, setKnown] = useState(typeof action === 'string' ? null : action)
  const [err, setErr] = useState('')
  const alive = useAlive()
  useEffect(() => {
    if (typeof action !== 'string') { setKnown(action); return }
    ctx.api.actions().then((d) => {
      if (!alive.current) return
      const a = actionsOf(d).find((x) => x.id === action)
      if (a) setKnown(a)
      else setErr('This operator has no such action.')
    }).catch((e) => { if (alive.current) setErr(e.message) })
  }, [action, ctx?.src]) // eslint-disable-line react-hooks/exhaustive-deps
  if (!known) return <Window title={title || 'Make it reconcile'} onClose={onClose}>{err ? <Say tone="danger">{err}</Say> : <Busy>Reading the cluster…</Busy>}</Window>
  return <DoForm key={`${known.id} ${JSON.stringify(given || {})}`} ctx={ctx} action={known} given={given} title={title} onRan={onRan} onClose={onClose} />
}

function DoForm({ ctx, action, given, title, onRan, onClose }) {
  const [args, setArgs] = useState(() => startArgs(action, given))
  const [plan, setPlan] = useState(null) // { key, ...previewOf } or { key, err }
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const [sure, setSure] = useState(false)
  const [ran, setRan] = useState(null)
  const [back, setBack] = useState(false)
  const alive = useAlive()
  const wrong = useMemo(() => argsWrong(action, args), [action, args])
  const ok = action.can && !Object.keys(wrong).length
  const key = JSON.stringify(args)
  const asked = useRef('')
  useEffect(() => {
    if (!ok || ran) return undefined
    asked.current = key
    const t = setTimeout(() => {
      ctx.api.previewAction(action.id, args)
        .then((r) => { if (alive.current && asked.current === key) setPlan({ key, ...previewOf(r) }) })
        .catch((e) => { if (alive.current && asked.current === key) setPlan({ key, err: e.message }) })
    }, plan ? 350 : 0)
    return () => clearTimeout(t)
  }, [key, ok, ran]) // eslint-disable-line react-hooks/exhaustive-deps

  const run = async () => {
    setBusy(true); setErr('')
    const at = Date.now()
    try {
      const r = resultOf(await ctx.api.runAction(action.id, args), action)
      r.at = r.at || at
      r.kubectl = hidePasswords(r.kubectl.length ? r.kubectl : plan.kubectl, action, args)
      noteDone(ctx.src, { at: r.at, label: action.label, kubectl: r.kubectl })
      onRan?.(r)
      if (alive.current) setRan(r)
    } catch (e) { if (alive.current) setErr(e.message) }
    if (alive.current) setBusy(false)
  }
  if (back && ran?.undo.action) return <DoDialog ctx={ctx} action={ran.undo.action} args={ran.undo.args} title={`Undo: ${action.label}`} onClose={onClose} />
  return (
    <DoView action={action} title={title} args={args} wrong={wrong} plan={ok && plan ? { ...plan, stale: plan.key !== key, kubectl: hidePasswords(plan.kubectl, action, args) } : null} ok={ok}
      busy={busy} err={err} sure={sure} setSure={setSure} ran={ran} state={ctx.state} passes={ctx.passes}
      onArg={(k, v) => { setArgs((a) => ({ ...a, [k]: v })); setSure(false); setErr('') }} onRun={run} onUndo={() => setBack(true)} onClose={onClose}
      onOpenPass={(id) => { onClose?.(); ctx.openPass?.(id) }} />
  )
}

export function DoView({ action, title, args, wrong = {}, plan, ok, busy, err, sure, setSure, ran, state, passes, onArg, onRun, onUndo, onClose, onOpenPass }) {
  const same = sameAsNow(action, args)
  const ready = ok && plan && !plan.err && !plan.stale && !busy && (!action.danger || sure)
  if (ran) return <Window title={title || action.label} sub="Done" onClose={onClose}><DoOutcome ran={ran} passes={passes} state={state} onUndo={onUndo} onClose={onClose} onOpenPass={onOpenPass} /></Window>
  return (
    <Window title={title || action.label} sub={action.says} onClose={onClose}>
      <form className="space-y-3" onSubmit={(e) => { e.preventDefault(); if (ready) onRun() }}>
        {!action.can && <Say tone="warn">{`Not possible: ${action.why}`}</Say>}
        {action.fields.map((f, i) => <ArgField key={f.name} f={f} first={i === 0} value={args[f.name]} wrong={args[f.name] ? wrong[f.name] : ''} onChange={(v) => onArg(f.name, v)} />)}
        {same && <Say tone="warn">This is what it is now, so nothing would change and the operator may have nothing to do.</Say>}
        {state?.status === 'stopped' && <Say tone="warn">The operator is stopped. It sees this change only when it runs on.</Say>}
        <section aria-label="What it runs" className="space-y-1.5" aria-busy={!!plan?.stale}>
          <H>What it runs</H>
          {!ok ? <p className="text-xs text-muted">{action.can ? 'Fill in the fields to see the commands.' : 'Nothing.'}</p>
            : !plan ? <Busy>Working out the commands…</Busy>
              : plan.err ? <Say tone="danger">{plan.err}</Say>
                : (
                  <div className={plan.stale ? 'opacity-60' : ''}>
                    <Code text={plan.kubectl.join('\n')} label="the kubectl commands" max="max-h-52" />
                    {plan.says && plan.says !== action.says && <p className="mt-1.5 text-xs text-fg">{plan.says}</p>}
                    {plan.changes.length > 0 && <ul className="mt-1.5 list-disc space-y-0.5 pl-4 text-xs text-fg">{plan.changes.map((c) => <li key={c}>{c}</li>)}</ul>}
                    {plan.warn && <Say tone="warn" className="mt-1.5">{plan.warn}</Say>}
                    <Then rows={plan.then} />
                  </div>
                )}
        </section>
        {action.undo && <p className="text-xs text-muted">{`To undo it: ${action.undo}`}</p>}
        {action.risk && action.can && <Say tone="warn">{action.risk}</Say>}
        {action.danger && action.can && (
          <label className="flex items-start gap-2 text-xs text-fg"><input type="checkbox" className="mt-0.5" checked={!!sure} onChange={(e) => setSure(e.target.checked)} />
            <span>This can disrupt the databases of this cluster. Do it.</span></label>
        )}
        {err && <Say tone="danger">{`It was not done: ${err}`}</Say>}
        <div className="flex justify-end gap-2 border-t pt-3">
          <Button type="button" variant="outline" onClick={onClose}>Cancel</Button>
          <Button type="submit" variant={action.danger ? 'danger' : 'primary'} disabled={!ready} why={!action.can ? action.why : action.danger && !sure && plan ? 'Tick the box first' : 'The commands have to be known first'}>{busy ? 'Running…' : 'Run it'}</Button>
        </div>
      </form>
    </Window>
  )
}

// Then is what the operator is expected to do with the change.
const Then = ({ rows = [] }) => rows.length > 0 && (
  <section aria-label="What the operator will do" className="mt-2 space-y-1"><H>What the operator will do</H><ul className="list-disc space-y-0.5 pl-4 text-xs text-muted">{rows.map((x) => <li key={x}>{x}</li>)}</ul></section>
)

function ArgField({ f, first, value, wrong, onChange }) {
  const props = { autoFocus: first, className: inputCls, value: value ?? '', 'aria-invalid': wrong ? 'true' : undefined, required: f.required, onChange: (e) => onChange(e.target.value) }
  const hint = [f.now && f.type !== 'password' && f.type !== 'select' ? `Now: ${f.now}.` : '', f.hint].filter(Boolean).join(' ')
  return (
    <div>
      <Field label={f.label} hint={wrong ? undefined : hint || undefined}>
        {f.type === 'select' ? (
          <select {...props}>
            {!f.options.some((o) => o.value === (value ?? '')) && <option value="">Pick one</option>}
            {f.options.map((o) => <option key={o.value} value={o.value}>{o.label}{o.value === f.now ? ' (now)' : ''}</option>)}
          </select>
        ) : f.type === 'textarea' ? <textarea rows={4} spellCheck={false} {...props} className={`${inputCls} font-mono text-xs`} placeholder={f.placeholder} />
          : <input {...props} list={f.options.length ? `do-${f.name}` : undefined} type={f.type === 'number' ? 'number' : f.type === 'password' ? 'password' : 'text'} min={f.min} max={f.max} step={f.type === 'number' ? 1 : undefined} placeholder={f.placeholder} autoComplete={f.type === 'password' ? 'new-password' : 'off'} spellCheck={false} />}
      </Field>
      {f.type !== 'select' && f.options.length > 0 && <datalist id={`do-${f.name}`}>{f.options.map((o) => <option key={o.value} value={o.value}>{o.label}</option>)}</datalist>}
      {wrong && <p role="alert" className="mt-1 text-xs text-danger">{wrong}</p>}
    </div>
  )
}

const WAIT = 60000

export function DoOutcome({ ran, passes, state, now: given, onUndo, onClose, onOpenPass }) {
  const pass = passAfter(passes, ran.at)
  const tick = useNow(!pass && given === undefined, 2000)
  const now = given ?? tick
  // Run it, which had the focus, is gone: without this Escape would reach nothing.
  const close = useRef(null)
  useEffect(() => { close.current?.focus({ preventScroll: true }) }, [])
  return (
    <div className="space-y-3">
      <Say tone="ok" role="status">{ran.says}</Say>
      {pass ? (
        <div className="rounded-lg border px-3 py-2 text-xs">
          <div className="font-medium text-fg">{pass.durMs < 0 ? 'A pass is running since' : pass.class === 'quiet' ? 'The first pass after it changed nothing' : 'The first pass after it that did something'}</div>
          <div className="text-muted"><Time at={pass.start} format="time" />{` · ${pass.object} · ${pass.durMs < 0 ? 'running' : passTime(pass.durMs)} · ${pass.why?.text || 'the reason is not known'}`}</div>
          {(pass.err || pass.durMs >= 0) && <div className="mt-0.5 break-words text-fg">{pass.err || pass.did}</div>}
          <Button size="sm" variant="outline" className="mt-1.5" onClick={() => onOpenPass(pass.id)}>Open the pass</Button>
        </div>
      ) : state?.status === 'stopped' ? <Say tone="warn">The operator is stopped. The pass comes when it runs on.</Say>
        : now - ran.at < WAIT ? <Busy>Waiting for the operator’s next pass…</Busy>
          : <Say tone="quiet">No pass has come in a minute. The operator may not watch what was changed, or may not be running.</Say>}
      <Then rows={ran.then} />
      {(ran.undo.says || ran.undo.kubectl.length > 0) && (
        <section aria-label="Undo" className="space-y-1.5">
          <H>To undo it</H>
          {ran.undo.says && <p className="text-xs text-fg">{ran.undo.says}</p>}
          {ran.undo.kubectl.length > 0 && <Code text={ran.undo.kubectl.join('\n')} label="the commands that undo it" max="max-h-40" />}
        </section>
      )}
      <details className="text-xs"><summary className="cursor-pointer text-muted hover:text-fg">What was run</summary><div className="mt-1.5"><Code text={ran.kubectl.join('\n')} label="the kubectl commands" max="max-h-52" /></div></details>
      <div className="flex justify-end gap-2 border-t pt-3">
        {ran.undo.action && <Button variant="outline" onClick={onUndo}>Undo it…</Button>}
        <Button ref={close} onClick={onClose}>Close</Button>
      </div>
    </div>
  )
}

export const passTime = (ms) => (ms < 0 ? 'running' : ms < 1000 ? `${Math.round(ms)} ms` : `${(ms / 1000).toFixed(2)} s`)
