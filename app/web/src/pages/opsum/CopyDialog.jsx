import { useEffect, useId, useRef, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { Button, inputCls } from '../../components/ui.jsx'
import { opsGet, opsPost } from '../../lib/opsApi.js'
import { openStackInDesigner } from '../../lib/stackNav.js'
import Sheet from '../opdebug/Sheet.jsx'
import { Cmd, Failed, Fold, Pick, Tone, Waiting, linkCls } from './bits.jsx'

// CopyDialog: a copy of a captured cluster on this machine. The changes and the stack file are shown
// first; nothing is made before a button is pressed. On a copy that runs, a problem can be made to
// happen, step by step, and undone.
// Props: { ctx, problem (the opsProblem to make happen, or null), onClose }.

const KIND = { changed: 'Changed', removed: 'Removed', added: 'Added', kept: 'Kept, worth knowing' }
const ORDER = ['changed', 'removed', 'added', 'kept']

// copyParams writes the options as the server reads them.
export const copyParams = (o) => ({ options: 1, name: o.name, nodes: o.nodes, cpus: o.cpus, memoryGb: o.memoryGb, storageGb: o.storageGb, backup: o.backup, monitor: o.monitor, perfsim: o.perfsim, delve: o.delve, vault: o.vault })

export default function CopyDialog({ ctx, problem, onClose }) {
  const [cluster, setCluster] = useState(problem?.cluster || (ctx.cluster === 'all' ? '' : ctx.cluster))
  const [plan, setPlan] = useState(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState('')
  const [file, setFile] = useState('')
  const [made, setMade] = useState(null) // { stackId, name, deployed, problem }
  const [open, setOpen] = useState(null) // the copy whose "Make it happen" is shown
  const alive = useRef(true)
  const turn = useRef(0)
  useEffect(() => { alive.current = true; return () => { alive.current = false } }, [])

  const load = async (params = {}) => {
    const mine = ++turn.current
    setBusy('load'); setError('')
    try {
      const p = await opsGet('copy', { src: ctx.src, cluster, problem: problem?.id, ...params })
      if (!alive.current || mine !== turn.current) return
      setPlan(p); setFile(p.file || '')
    } catch (e) { if (alive.current && mine === turn.current) setError(e.message) }
    if (alive.current && mine === turn.current) setBusy('')
  }
  const many = (ctx.report?.clusters || []).filter((c) => c.obj)
  useEffect(() => { if (cluster || many.length < 2) load() }, [ctx.src, cluster]) // eslint-disable-line react-hooks/exhaustive-deps

  const make = async (deploy) => {
    setBusy(deploy ? 'deploy' : 'create'); setError('')
    try {
      const r = await opsPost('copy', { file, deploy })
      if (alive.current) setMade(r)
    } catch (e) { if (alive.current) setError(e.message) }
    if (alive.current) setBusy('')
  }
  const toStack = (id) => { onClose(); openStackInDesigner(null, id) }

  return (
    <Sheet title={open ? `Make it happen on ${open.name}` : 'Deploy a copy'} onClose={onClose}>
      {open ? <MakeIt ctx={ctx} copy={open} problem={problem} onBack={() => setOpen(null)} onStack={() => toStack(open.stack)} />
        : made ? <Made ctx={ctx} made={made} problem={problem} onStack={() => toStack(made.stackId)} onMake={setOpen} cluster={cluster} />
          : (
            <div className="space-y-4">
              {many.length > 1 && <Pick label="Cluster" value={cluster} options={[['', 'Pick a cluster'], ...many.map((c) => [c.id, c.label])]} onChange={(v) => { setPlan(null); setCluster(v) }} />}
              {error && <Failed error={error} onAgain={plan ? undefined : () => load()} />}
              {plan ? <PlanBody ctx={ctx} plan={plan} file={file} setFile={setFile} busy={busy} onOptions={(o) => load(copyParams(o))} onMake={make} onOpen={setOpen} />
                : !error && (cluster || many.length < 2 ? <Waiting>Writing the stack file…</Waiting> : null)}
            </div>
          )}
    </Sheet>
  )
}

// ---------------------------------------------------------------- the plan

export function PlanBody({ ctx, plan, file, setFile, busy = '', onOptions, onMake, onOpen }) {
  const [view, setView] = useState('changes')
  if (!plan.ok) return <p className="text-[13px]">{plan.why || 'This cluster cannot be copied.'}</p>
  const edited = file !== plan.file
  const bad = (plan.issues || []).filter((i) => i.level === 'error')
  return (
    <>
      <p className="text-[13px]">{plan.says} <span className="text-muted">It is not the captured cluster: storage, node sizes, network and data differ.</span></p>
      {plan.copies?.length > 0 && <Copies copies={plan.copies} onOpen={onOpen} />}
      <Options plan={plan} edited={edited} busy={busy} onOptions={onOptions} />
      <div>
        <div role="tablist" aria-label="What is deployed" className="flex gap-1 border-b">
          {[['changes', `What was changed (${plan.changes.length})`], ['file', 'The stack file']].map(([id, label]) => (
            <button key={id} type="button" role="tab" aria-selected={view === id} onClick={() => setView(id)}
              className={`-mb-px border-b-2 px-3 py-1.5 text-[13px] ${view === id ? 'border-primary font-semibold text-fg' : 'border-transparent text-muted hover:text-fg'}`}>{label}</button>
          ))}
        </div>
        <div role="tabpanel" className="pt-3">{view === 'changes' ? <Changes changes={plan.changes} /> : <File ctx={ctx} name={plan.name} file={file} setFile={setFile} edited={edited} onReset={() => setFile(plan.file)} />}</div>
      </div>
      <Issues issues={plan.issues} />
      <div className="flex flex-wrap items-center gap-2 border-t pt-3">
        <Button size="sm" disabled={!!busy || (bad.length > 0 && !edited)} why={bad.length > 0 ? 'What is wrong above has to be put right first.' : ''} onClick={() => onMake(true)}>{busy === 'deploy' ? 'Starting…' : 'Deploy the copy'}</Button>
        <Button size="sm" variant="outline" disabled={!!busy} onClick={() => onMake(false)}>{busy === 'create' ? 'Making the stack…' : 'Make the stack, deploy later'}</Button>
        <span className="text-xs text-muted">The stack is removed by itself after 8 hours, unless you change that.</span>
      </div>
    </>
  )
}

export function Changes({ changes = [] }) {
  return (
    <div className="space-y-3">
      {ORDER.map((kind) => {
        const l = changes.filter((c) => c.kind === kind)
        if (!l.length) return null
        return (
          <section key={kind}>
            <h3 className="text-xs font-semibold text-muted">{KIND[kind]}</h3>
            <ul className="mt-1 divide-y">
              {l.map((c) => (
                <li key={c.key} className="py-1.5 text-[13px]">
                  <div className="[overflow-wrap:anywhere]"><span className="font-medium">{c.what}</span>
                    {c.was && c.now ? <span>: {c.was} <span aria-label="becomes">→</span> {c.now}</span> : (c.was || c.now) && <span>: {c.was || c.now}</span>}</div>
                  <div className="text-xs text-muted">{c.why}{c.paths?.length > 0 && <Paths paths={c.paths} />}</div>
                </li>
              ))}
            </ul>
          </section>
        )
      })}
    </div>
  )
}
function Paths({ paths }) {
  const short = paths.slice(0, 3)
  return <span title={paths.join('\n')} className="block font-mono text-[11px] [overflow-wrap:anywhere]">{short.join(', ')}{paths.length > 3 ? ` and ${paths.length - 3} more` : ''}</span>
}

function File({ ctx, name, file, setFile, edited, onReset }) {
  const id = useId()
  const save = () => {
    const url = URL.createObjectURL(new Blob([file], { type: 'application/yaml' }))
    const a = document.createElement('a')
    a.href = url; a.download = `${name}.yaml`; a.click()
    setTimeout(() => URL.revokeObjectURL(url), 1000)
  }
  return (
    <div>
      <div className="mb-1.5 flex flex-wrap items-center gap-2 text-xs text-muted">
        <label htmlFor={id} className="min-w-0 flex-1">This file, as it stands here, is what is made. You can change it.{edited && <b className="font-semibold text-fg"> It was changed.</b>}</label>
        {edited && <Button size="sm" variant="outline" onClick={onReset}>Undo my changes</Button>}
        <Button size="sm" variant="outline" onClick={() => ctx.copy(file, 'The stack file is copied.')}>Copy</Button>
        <Button size="sm" variant="outline" onClick={save}>Download</Button>
      </div>
      <textarea id={id} spellCheck={false} value={file} onChange={(e) => setFile(e.target.value)} className={`${inputCls} h-80 w-full whitespace-pre p-2 font-mono text-[11px] leading-[17px]`} />
    </div>
  )
}

const CHECKS = [
  ['backup', 'Backups to SeaweedFS', 'An object store in the stack, in place of the captured one.'],
  ['monitor', 'Monitor with PMM', 'A PMM server in the stack.'],
  ['perfsim', 'Performance Sim', 'Puts load on the copy, and makes problems happen that need load.'],
  ['delve', 'Run the operator under Delve', 'The copy opens in the Operator debugger.'],
  ['vault', 'Encryption at rest', 'Keys in an OpenBao node of the stack.'],
]
const same = (a, b) => JSON.stringify(copyParams(a)) === JSON.stringify(copyParams(b))

export function Options({ plan, edited, busy, onOptions }) {
  const [o, setO] = useState(plan.options)
  useEffect(() => setO(plan.options), [plan])
  const num = (key, label, min, max) => (
    <label className="text-xs text-muted">{label}
      <input type="number" min={min} max={max} value={o[key] || ''} onChange={(e) => setO({ ...o, [key]: Number(e.target.value) })} className={`${inputCls} mt-1 block w-24 px-2 py-1 text-sm`} />
    </label>
  )
  const changed = !same(o, plan.options)
  return (
    <form className="rounded-xl border p-3" onSubmit={(e) => { e.preventDefault(); if (changed) onOptions(o) }}>
      <div className="flex flex-wrap gap-3">
        <label className="text-xs text-muted">Name of the stack
          <input value={o.name} maxLength={60} onChange={(e) => setO({ ...o, name: e.target.value })} className={`${inputCls} mt-1 block w-52 px-2 py-1 text-sm`} />
        </label>
        {num('nodes', 'Nodes', 1, 3)}{num('cpus', 'CPUs', 2, 128)}{num('memoryGb', 'Memory, GiB', 4, 1024)}{num('storageGb', 'Volumes up to, GiB', 1, 500)}
      </div>
      <div className="mt-3 grid gap-x-4 gap-y-1.5 sm:grid-cols-2">
        {CHECKS.map(([key, label, what]) => {
          const why = plan.can?.[key]
          return (
            <label key={key} className={`flex items-start gap-2 text-[13px] ${why ? 'opacity-70' : ''}`}>
              <input type="checkbox" className="mt-0.5" disabled={!!why} checked={!!o[key]} onChange={(e) => setO({ ...o, [key]: e.target.checked })} />
              <span>{label}<span className="block text-xs text-muted">{why || what}</span></span>
            </label>
          )
        })}
      </div>
      {changed && (
        <div className="mt-3 flex flex-wrap items-center gap-2">
          <Button size="sm" type="submit" disabled={!!busy}>{busy === 'load' ? 'Writing the stack file…' : 'Write the stack file again'}</Button>
          <span className="text-xs text-muted">{edited ? 'Your own changes to the file will be lost.' : 'The file below does not have these options yet.'}</span>
        </div>
      )}
    </form>
  )
}

export function Issues({ issues = [] }) {
  if (!issues?.length) return null
  const tone = { error: ['bad', 'To put right'], warning: ['warn', 'Take note'], info: ['none', 'Good to know'] }
  return (
    <ul aria-label="What DBCanvas says about the stack" className="space-y-1 rounded-xl border p-3 text-[13px]">
      {issues.map((i, n) => { const [t, word] = tone[i.level] || tone.info; return <li key={n} className="flex items-start gap-2"><Tone tone={t} className="shrink-0 text-xs font-semibold">{word}</Tone><span className="min-w-0 [overflow-wrap:anywhere]">{i.message}</span></li> })}
    </ul>
  )
}

const STATUS = { running: ['good', 'Running'], deploying: ['change', 'Being deployed'], failed: ['bad', 'Failed'], 'not deployed': ['none', 'Not deployed'] }
export function Copies({ copies, onOpen }) {
  return (
    <div className="rounded-xl border p-3">
      <h3 className="text-xs font-semibold text-muted">{copies.length === 1 ? 'There is a copy of this cluster already' : `There are ${copies.length} copies of this cluster already`}</h3>
      <ul className="mt-1 space-y-1">
        {copies.map((c) => {
          const [tone, word] = STATUS[c.status] || STATUS['not deployed']
          return (
            <li key={`${c.stack}/${c.frame}`} className="flex flex-wrap items-center gap-3 text-[13px]">
              <span className="font-medium">{c.name}</span><Tone tone={tone} className="text-xs">{word}</Tone>
              {c.ready ? <button type="button" className={linkCls} onClick={() => onOpen(c)}>Make a problem happen on it</button> : c.why && <span className="text-xs text-muted">{c.why}</span>}
            </li>
          )
        })}
      </ul>
    </div>
  )
}

// ---------------------------------------------------------------- after it was made

function Made({ ctx, made, problem, cluster, onStack, onMake }) {
  const [at, setAt] = useState(null)
  const [error, setError] = useState('')
  useEffect(() => {
    if (!made.deployed) return undefined
    let stop = false, timer = 0
    const look = async () => {
      try {
        const v = await opsGet('make', { src: ctx.src, cluster, problem: problem?.id })
        if (stop) return
        setAt(v.copies.find((c) => c.stack === made.stackId) || null); setError('')
      } catch (e) { if (!stop) setError(e.message) }
      if (!stop) timer = setTimeout(look, 5000)
    }
    look()
    return () => { stop = true; clearTimeout(timer) }
  }, [made.stackId]) // eslint-disable-line react-hooks/exhaustive-deps
  return <MadeBody made={made} at={at} error={error} problem={problem} onStack={onStack} onMake={onMake} />
}

export function MadeBody({ made, at, error, problem, onStack, onMake }) {
  const [tone, word] = STATUS[at?.status || (made.deployed ? 'deploying' : 'not deployed')]
  return (
    <div className="space-y-3 text-[13px]">
      <p>Stack <b className="font-semibold">{made.name}</b> is made. <Tone tone={tone}>{word}</Tone></p>
      {made.problem && <Failed error={made.problem} />}
      {error && <Failed error={error} />}
      {made.deployed && !at?.ready && <p className="text-muted">Building the cluster takes some minutes. You can close this: the stack goes on by itself, and Deploy a copy shows it when you come back.</p>}
      {at?.ready && <p>The cluster is there. Its database pods can still be starting.</p>}
      <div className="flex flex-wrap gap-2">
        <Button size="sm" variant={at?.ready ? 'outline' : 'primary'} onClick={onStack}>Open the stack</Button>
        {at?.ready && <Button size="sm" onClick={() => onMake(at)}>{problem ? 'Make this problem happen' : 'Make a problem happen'}</Button>}
      </div>
    </div>
  )
}

// ---------------------------------------------------------------- make it happen

export function MakeIt({ ctx, copy, problem, onBack, onStack }) {
  const [v, setV] = useState(null)
  const [error, setError] = useState('')
  const [n, setN] = useState(0)
  const running = v?.job?.status === 'running'
  useEffect(() => {
    let stop = false, timer = 0
    const look = async () => {
      let wait = 15000
      try {
        const r = await opsGet('make', { src: problem ? ctx.src : '', problem: problem?.id, stack: copy.stack, frame: copy.frame })
        if (stop) return
        setV(r); setError('')
        if (r.job?.status === 'running') wait = 3000
      } catch (e) { if (!stop) setError(e.message) }
      if (!stop) timer = setTimeout(look, wait)
    }
    look()
    return () => { stop = true; clearTimeout(timer) }
  }, [copy.stack, copy.frame, n]) // eslint-disable-line react-hooks/exhaustive-deps
  const act = async (id, action, confirm = '') => {
    setError('')
    try { await opsPost('make', { stack: copy.stack, frame: copy.frame, id, action, confirm }); setN((x) => x + 1); return true } catch (e) { setError(e.message); return false }
  }
  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center gap-2 text-[13px]">
        <button type="button" className={linkCls} onClick={onBack}>Back to the copy</button><span aria-hidden="true" className="text-muted">·</span>
        <button type="button" className={linkCls} onClick={onStack}>Open the stack</button>
      </div>
      {error && <Failed error={error} onAgain={v ? undefined : () => setN((x) => x + 1)} />}
      {v ? <MakeBody ctx={ctx} v={v} name={copy.name} running={running} onAct={act} /> : !error && <Waiting>Asking the copy…</Waiting>}
    </div>
  )
}

export function MakeBody({ ctx, v, name, running, onAct }) {
  const want = v.scenarios.find((s) => s.id === v.id)
  const effect = v.scenarios.find((s) => s.made)
  const rest = v.scenarios.filter((s) => s !== want && s !== effect)
  const card = (s, open) => <Scenario key={s.id} ctx={ctx} s={s} name={name} open={open} busy={running} other={effect && effect !== s ? effect.title : ''} onAct={onAct} />
  return (
    <>
      <p className="text-[13px] text-muted">This breaks stack <b className="font-semibold text-fg">{name}</b> on purpose. It works only on a cluster that was deployed as a copy; the captured cluster is never touched.</p>
      {v.why && <p className="text-[13px]">{v.why}</p>}
      {v.job && <Job job={v.job} />}
      {effect && effect !== want && card(effect, true)}
      {want && card(want, true)}
      {rest.length > 0 && <Fold title={want ? 'Other problems' : 'Problems that can be made here'} note={`${rest.length}`} open={!want && !effect}><div className="space-y-2 pt-1">{rest.map((s) => card(s, false))}</div></Fold>}
    </>
  )
}

const STEP = { '': ['none', 'To do'], running: ['change', 'At work'], done: ['good', 'Done'], failed: ['bad', 'Failed'] }
export function Job({ job }) {
  const word = { running: job.action === 'undo' ? 'Being undone' : 'Being made to happen', done: job.action === 'undo' ? 'Undone' : 'It has happened', failed: 'Stopped halfway' }[job.status]
  return (
    <section aria-label="The run" className="rounded-xl border p-3">
      <h3 role="status" className="text-[13px] font-semibold">{job.title}: {word}</h3>
      {job.error && <p className="mt-1 text-[13px] text-danger [overflow-wrap:anywhere]">{job.error}</p>}
      {job.status === 'failed' && job.action === 'do' && <p className="mt-1 text-xs text-muted">What was done up to here is kept, and Undo puts it back.</p>}
      <ol className="mt-2 space-y-1.5">
        {job.steps.map((s, i) => {
          const [tone, w] = STEP[s.state || '']
          return <li key={i} className="flex items-start gap-3 text-[13px]"><Tone tone={tone} className="w-16 shrink-0 text-xs">{w}</Tone><span className="min-w-0 [overflow-wrap:anywhere]">{s.title}{s.said && <span className="block text-xs text-muted">{s.said}</span>}</span></li>
        })}
      </ol>
    </section>
  )
}

export function Scenario({ ctx, s, name, open = false, busy, other = '', onAct }) {
  const [ask, setAsk] = useState(false)
  const [typed, setTyped] = useState('')
  const why = busy ? 'A run is at work on this copy.' : other ? `"${other}" is still in effect. Undo it first.` : ''
  const body = (
    <div className="space-y-2 text-[13px]">
      {s.not ? <p className="text-muted">{s.not}</p> : (
        <>
          <p>{s.what}</p>
          <p><span className="font-medium">What you will see.</span> {s.shows}</p>
          {s.undoes && <p><span className="font-medium">Undo.</span> {s.undoes}</p>}
          <Fold title={`The ${s.steps.length === 1 ? 'step' : `${s.steps.length} steps`}`}><ol className="list-decimal space-y-1.5 pl-4">{s.steps.map((x, i) => <li key={i}>{x.title}{x.cmd && <Cmd ctx={ctx} text={x.cmd} />}</li>)}</ol></Fold>
          {s.made ? <div className="flex flex-wrap items-center gap-3"><Tone tone="bad" className="font-medium">In effect</Tone><Button size="sm" disabled={busy} why="A run is at work on this copy." onClick={() => onAct(s.id, 'undo')}>Undo it</Button></div>
            : ask ? (
              <form className="flex flex-wrap items-end gap-2 rounded-lg bg-surface2/60 p-3" onSubmit={async (e) => { e.preventDefault(); if (typed === name && await onAct(s.id, 'do', typed)) { setAsk(false); setTyped('') } }}>
                <label className="text-xs">Type <b className="font-semibold">{name}</b> to break this copy
                  <input autoFocus value={typed} onChange={(e) => setTyped(e.target.value)} autoComplete="off" className={`${inputCls} mt-1 block w-60 px-2 py-1 text-sm`} />
                </label>
                <Button size="sm" type="submit" variant="danger" disabled={typed !== name || busy}>Make it happen</Button>
                <Button size="sm" type="button" variant="outline" onClick={() => { setAsk(false); setTyped('') }}>Cancel</Button>
              </form>
            ) : <Button size="sm" variant="outline" disabled={!!why} why={why} onClick={() => setAsk(true)}>Make it happen…</Button>}
          {why && !s.made && <p className="text-xs text-muted">{why}</p>}
        </>
      )}
    </div>
  )
  if (!open) return <Fold title={s.title} note={s.not ? 'not on this copy' : ''}>{body}</Fold>
  return <section aria-label={s.title} className="rounded-xl border p-3"><h3 className="mb-1.5 flex items-center gap-2 text-sm font-semibold"><Icon.Play size={13} aria-hidden="true" />{s.title}</h3>{body}</section>
}
