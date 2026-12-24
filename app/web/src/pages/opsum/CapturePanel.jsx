import { useCallback, useEffect, useId, useRef, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { Button, Field, inputCls } from '../../components/ui.jsx'
import { FORM, GIVEN, captureApi, clusterDetail, clusterName, jobSay, linesOf, namespacesOf, optionsOf, optionsText, queryOf, sentence, toggleNamespace } from '../../lib/opsCapture.js'
import { usePolling } from '../../lib/usePolling.jsx'
import { Cmd, Failed, Fold, Panel, Tone, linkCls } from './bits.jsx'

// CapturePanel: take a capture of a running cluster. { ctx, onDone(dumpId) }, also with no capture open.
//
// A capture is a job of the server. The panel follows the ones that run, whoever started them, and goes
// to the finished one only when it was started here. A pasted kubeconfig lives in this component and in
// the one request that starts the capture; it is dropped as soon as the server has taken it.

const label = 'text-xs font-medium text-muted'

function Clusters({ clusters, picked, onPick }) {
  const name = useId()
  const row = (src, title, detail, job) => (
    <label key={src} className={`flex cursor-pointer items-start gap-2.5 rounded-lg border px-3 py-2 text-[13px] ${picked === src ? 'border-primary bg-primary/5' : 'hover:bg-surface2'}`}>
      <input type="radio" name={name} value={src} checked={picked === src} onChange={() => onPick(src)} className="mt-0.5 accent-[var(--primary)]" />
      <span className="min-w-0 flex-1">
        <span className="font-medium [overflow-wrap:anywhere]">{title}</span>
        <span className="block text-xs text-muted [overflow-wrap:anywhere]">{detail}</span>
      </span>
      {job?.status === 'running' && <Tone tone="change" className="text-xs">Capturing</Tone>}
    </label>
  )
  return (
    <fieldset>
      <legend className={`${label} mb-1.5`}>Cluster</legend>
      <div className="grid gap-2 md:grid-cols-2">
        {clusters.map((c) => row(c.src, clusterName(c), clusterDetail(c), c.job))}
        {row(GIVEN, 'Another cluster, by its kubeconfig', 'Used for this capture only, and not stored')}
      </div>
    </fieldset>
  )
}

// Kubeconfig takes one by paste, drop or file. onChange({ text, context, ok, namespaces, namespacesSay }).
export function Kubeconfig({ value, onChange, start = null }) {
  const [text, setText] = useState(value?.text || '')
  const [seen, setSeen] = useState(start) // the server's answer for this text
  const [context, setContext] = useState(start?.context || '')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const file = useRef(null)
  const told = useRef(onChange)
  told.current = onChange

  useEffect(() => {
    if (!text.trim()) { setSeen(null); setError(''); setBusy(false); told.current({ text: '', ok: false, namespaces: [] }); return undefined }
    let over = false
    told.current({ text, context, ok: false, namespaces: [] })
    const t = setTimeout(async () => {
      setBusy(true); setError('')
      try {
        const r = await captureApi.kubeconfig({ kubeconfig: text, context, try: true })
        if (over) return
        setSeen(r)
        told.current({ text, context: r.context, ok: !r.problem, namespaces: r.namespaces || [], namespacesSay: r.namespacesSay || '' })
      } catch (e) {
        if (!over) { setSeen(null); setError(e.message) }
      } finally { if (!over) setBusy(false) }
    }, 400)
    return () => { over = true; clearTimeout(t) }
  }, [text, context])

  const take = (t) => { setContext(''); setText(t) } // another text has other contexts
  const read = async (f) => {
    if (!f) return
    if (f.size > 1 << 20) { setError('That file is too large to be a kubeconfig.'); return }
    take(await f.text())
  }
  const now = seen?.contexts?.find((c) => c.name === (context || seen.context))
  return (
    <div className="space-y-2.5 rounded-lg border p-3">
      <Field label="Kubeconfig" hint="Export one that has everything in it: kubectl config view --raw --flatten --minify">
        <textarea rows={6} spellCheck={false} autoComplete="off" value={text} onChange={(e) => take(e.target.value)} placeholder="Paste it here, or drop its file"
          onDragOver={(e) => e.preventDefault()} onDrop={(e) => { const f = e.dataTransfer.files?.[0]; if (f) { e.preventDefault(); read(f) } }} className={`${inputCls} w-full font-mono text-xs`} />
      </Field>
      <div className="flex flex-wrap items-center gap-2">
        <input ref={file} type="file" tabIndex={-1} aria-label="A kubeconfig file" className="hidden" onChange={(e) => { read(e.target.files?.[0]); e.target.value = '' }} />
        <Button type="button" size="sm" variant="outline" onClick={() => file.current?.click()}><Icon.Upload size={13} /> Choose a file</Button>
        {text && <Button type="button" size="sm" variant="ghost" onClick={() => take('')}>Clear</Button>}
        {seen?.contexts?.length > 1 && (
          <label className="inline-flex items-center gap-1.5 text-xs"><span className="text-muted">Context</span>
            <select className={inputCls} value={context || seen.context} onChange={(e) => setContext(e.target.value)}>
              {seen.contexts.map((c) => <option key={c.name} value={c.name}>{c.name}{c.problem ? ' (cannot be used)' : ''}</option>)}
            </select>
          </label>
        )}
      </div>
      <div role="status" className="text-xs">
        {busy ? <span className="text-muted">Trying it…</span>
          : seen && !seen.problem ? <Tone tone="good">{`It answers: Kubernetes ${seen.version}${now ? ` at ${now.server}, as ${now.user}` : ''}.`}</Tone>
            : seen?.problem ? <Tone tone="bad">{sentence(seen.problem)}</Tone> : null}
      </div>
      {error && <Failed error={sentence(error)} />}
      <p className="text-xs text-muted">The collector reads from the cluster and opens a connection to each database pod for its summary. The kubeconfig is not written to a disk, a log or the database, and is gone when the capture ends. One that signs in by running a program, or points at files, is refused.</p>
    </div>
  )
}

// Options are the collector's, and what DBCanvas does where the collector has none.
export function Options({ form, set, resources = [], namespaces = [], namespacesSay = '', extra = true, minutes = 20 }) {
  const picked = namespacesOf(form.ns)
  const bad = linesOf(form.lines) === null
  return (
    <div className="space-y-3.5">
      <div>
        <Field label="Namespaces" hint={picked.length ? 'Name the operator’s namespace too when it is another one: without it the operator’s log is missing.' : 'Empty takes them all.'}>
          <input className={`${inputCls} w-full max-w-xl`} value={form.ns} spellCheck={false} placeholder="All of them" onChange={(e) => set({ ns: e.target.value })} />
        </Field>
        {namespaces.length > 0 && (
          <div role="group" aria-label="The cluster's namespaces" className="mt-1.5 flex max-h-24 flex-wrap gap-1.5 overflow-y-auto">
            {namespaces.map((n) => (
              <button key={n} type="button" aria-pressed={picked.includes(n)} onClick={() => set({ ns: toggleNamespace(form.ns, n) })}
                className={`rounded-full border px-2.5 py-0.5 text-xs ${picked.includes(n) ? 'border-primary bg-primary/10 font-medium text-primary' : 'text-muted hover:bg-surface2 hover:text-fg'}`}>{n}</button>
            ))}
          </div>
        )}
        {namespacesSay && <p className="mt-1 text-xs text-muted">{`The namespaces could not be listed: ${namespacesSay}`}</p>}
      </div>
      <div className="flex flex-wrap gap-x-6 gap-y-3">
        <Field label="Custom resources" hint="Whose clusters, summaries and files are looked for.">
          <select className={inputCls} value={form.resource} onChange={(e) => set({ resource: e.target.value })}>
            {resources.map((r) => <option key={r.id} value={r.id}>{r.label}{r.id ? ` (${r.id})` : ''}</option>)}
          </select>
        </Field>
        <Field label="Log lines per container" hint={bad ? 'A whole number, or empty for all of them.' : 'The last ones. Empty takes whole logs.'}>
          <input className={`${inputCls} w-32`} inputMode="numeric" aria-invalid={bad} value={form.lines} placeholder="All" onChange={(e) => set({ lines: e.target.value })} />
        </Field>
      </div>
      <Check on={form.summaries} set={(v) => set({ summaries: v })} title="Database summaries" text="pt-mysql-summary, pt-mongodb-summary or pg_gather for each database pod. The Database tab reads them. They sign in to the database and take most of the time." />
      {extra
        ? <Check on={form.extra} set={(v) => set({ extra: v })} title="What the collector leaves out" text="Logs from before the last restart, Services, who changed which field, creation times, how full the volumes are (one df in each pod that has one), and the names of the keys in Secrets, never their values. Read from this cluster and added as dbcanvas-extra/." />
        : <p className="text-xs text-muted">Logs from before a restart, field managers and the key names of Secrets are only added for clusters DBCanvas runs. For this one they are asked for under What is missing.</p>}
      <p className="text-xs text-muted">{`A capture may take up to ${minutes} minutes.`}</p>
    </div>
  )
}

function Check({ on, set, title, text }) {
  return (
    <label className="flex max-w-3xl cursor-pointer items-start gap-2 text-[13px]">
      <input type="checkbox" checked={on} onChange={(e) => set(e.target.checked)} className="mt-0.5 accent-[var(--primary)]" />
      <span><span className="font-medium">{title}</span><span className="block text-xs text-muted">{text}</span></span>
    </label>
  )
}

// Command is the collector's own command line for these options, to run elsewhere.
export function Command({ ctx, commands = [], problem = '', guessed = false }) {
  const [old, setOld] = useState(false)
  if (problem) return <p role="alert" className="text-xs text-danger">{sentence(problem)}</p>
  const c = commands[old && commands.length > 1 ? 1 : 0]
  if (!c) return null
  return (
    <div className="space-y-1.5">
      <div className="flex flex-wrap items-baseline justify-between gap-2">
        <span className={label}>{`The command, for percona-toolkit ${c.version}${guessed && !old ? ' and later' : ''}`}</span>
        {commands.length > 1 && <button type="button" className={`${linkCls} text-xs`} aria-pressed={old} onClick={() => setOld((v) => !v)}>{old ? `For ${commands[0].version}` : `For ${commands[1].version}`}</button>}
      </div>
      <Cmd ctx={ctx} text={c.line} label="the collector's command" />
      <p className="text-xs text-muted">To run it elsewhere, put the path of your kubeconfig in place of kubeconfig.yaml, and drop the archive on this page.</p>
      {c.after?.length > 0 && <ul className="list-disc space-y-0.5 pl-4 text-xs text-muted">{c.after.map((t) => <li key={t}>{t}</li>)}</ul>}
    </div>
  )
}

// Job is how a capture goes, and what happened.
export function Job({ job, title = '', onOpen, now = Date.now() }) {
  const s = jobSay(job, now)
  if (!s) return null
  return (
    <div role={job.status === 'error' ? 'alert' : 'status'} className="rounded-lg border px-3 py-2 text-[13px]">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
        <Tone tone={s.tone} className="font-semibold">{s.head}</Tone>
        {title && <span className="text-muted">{title}</span>}
        {job.status === 'done' && job.dump > 0 && <button type="button" className={`${linkCls} ml-auto`} onClick={() => onOpen(job.dump)}>Open it</button>}
      </div>
      <p className="mt-0.5 [overflow-wrap:anywhere]">{s.text}</p>
      {job.status === 'running' && <p className="text-xs text-muted">It goes on if you leave this page. The bell says when it is done.</p>}
      {job.warnings?.length > 0 && (
        <Fold title={`${job.warnings.length} ${job.warnings.length > 1 ? 'things' : 'thing'} to know about it`} open={job.warnings.length < 4} className="mt-1">
          <ul className="list-disc space-y-0.5 pl-4 text-xs text-muted">{job.warnings.map((w, i) => <li key={i} className="[overflow-wrap:anywhere]">{w}</li>)}</ul>
        </Fold>
      )}
    </div>
  )
}

export default function CapturePanel({ ctx, onDone, start = null }) {
  const [info, setInfo] = useState(start?.info || null) // GET capture/options
  const [error, setError] = useState('')
  const [picked, setPicked] = useState(start?.picked || '')
  const [form, setForm] = useState({ ...FORM, ...start?.form })
  const [given, setGiven] = useState({ text: '', ok: false, namespaces: [] })
  const [name, setName] = useState('')
  const [cmd, setCmd] = useState(start?.cmd || null) // the command for these options
  const [spaces, setSpaces] = useState(start?.spaces || {}) // src → { list, say }
  const [mine, setMine] = useState(start?.mine || null) // { id, title, job }: the one started here
  const [busy, setBusy] = useState(false)
  const [failed, setFailed] = useState('')
  const set = (patch) => setForm((f) => ({ ...f, ...patch }))

  const load = useCallback(async () => {
    try { setInfo(await captureApi.options({})); setError('') } catch (e) { setError(e.message) }
  }, [])
  useEffect(() => { load() }, [load])
  const clusters = info?.clusters || []
  const src = picked || (clusters[0]?.src ?? (info ? GIVEN : ''))
  const here = clusters.find((c) => c.src === src)

  // Others' captures change the list; one that runs is looked at closely.
  const running = mine?.job.status === 'running' || clusters.some((c) => c.job?.status === 'running')
  const look = async () => {
    if (mine?.job.status === 'running') {
      try {
        const job = await captureApi.status(mine.id)
        // Idle: the server was restarted, and the capture ended with it.
        setMine((m) => (m?.id === mine.id ? { ...m, job: job.status === 'idle' ? { status: 'error', message: 'DBCanvas was restarted while it ran. Start it again.' } : job } : m))
        if (job.status !== 'running') { load(); if (job.status === 'done' && job.dump) onDone?.(job.dump) }
      } catch { /* the next look asks again */ }
      return
    }
    load()
  }
  usePolling(look, running ? 2000 : 20000, { enabled: !!info })

  const query = JSON.stringify(queryOf(src, form))
  useEffect(() => {
    if (!src) return undefined
    const stop = new AbortController()
    const t = setTimeout(() => captureApi.options(JSON.parse(query), stop.signal).then(setCmd).catch((e) => { if (!stop.signal.aborted) setCmd({ commands: [], problem: e.message }) }), 200)
    return () => { stop.abort(); clearTimeout(t) }
  }, [src, query])
  const wantSpaces = !!here && !spaces[src]
  const [open, setOpen] = useState(!!start?.open)
  useEffect(() => {
    if (!open || !wantSpaces) return
    setSpaces((m) => ({ ...m, [src]: { list: [], say: '' } }))
    captureApi.options({ src, clusters: 0, namespaces: 1 }).then((r) => setSpaces((m) => ({ ...m, [src]: { list: r.namespaces || [], say: r.namespacesSay || '' } })))
      .catch((e) => setSpaces((m) => ({ ...m, [src]: { list: [], say: e.message } })))
  }, [open, wantSpaces, src])

  const job = mine && mine.src === src ? mine.job : here?.job
  const isRunning = job?.status === 'running'
  const why = busy ? 'Starting' : isRunning ? 'A capture of this cluster is running' : cmd?.problem ? sentence(cmd.problem) : src === GIVEN && !given.ok ? 'Paste a kubeconfig that can be used first' : ''
  const begin = async () => {
    setBusy(true); setFailed('')
    try {
      const body = { src, options: optionsOf(form) }
      if (src === GIVEN) Object.assign(body, { kubeconfig: given.text, context: given.context, name: name.trim() })
      const r = await captureApi.start(body)
      setMine({ id: r.job, src, title: r.label, job: r.state })
      if (src === GIVEN) setGiven({ text: '', ok: false, namespaces: [] }) // and Kubeconfig is drawn anew, empty
    } catch (e) { setFailed(e.message) } finally { setBusy(false) }
  }
  const sp = src === GIVEN ? { list: given.namespaces, say: given.namespacesSay } : spaces[src]
  return (
    <Panel id="ops-capture" title="Capture now" sub="Runs pt-k8s-debug-collector against a running cluster. It changes nothing there, and the archive is kept here.">
      {error && !info ? <Failed error={sentence(error)} onAgain={load} /> : !info ? <p role="status" className="text-sm text-muted">Looking for clusters…</p> : (
        <div className="space-y-4">
          <Clusters clusters={clusters} picked={src} onPick={(s) => { setPicked(s); setFailed('') }} />
          {clusters.length === 0 && <p className="text-xs text-muted">No Kubernetes cluster is running in your stacks. A K3D cluster, or a Kubeadm one after kubeadm init, is listed here once it runs, and so is a cluster you add to Kubernetes States.</p>}
          {src === GIVEN && (
            <>
              <Kubeconfig key={mine?.src === GIVEN ? mine.id : 'new'} onChange={setGiven} />
              <Field label="Name" hint="What the capture is called here. Empty takes the context’s name.">
                <input className={`${inputCls} w-full max-w-sm`} value={name} maxLength={80} onChange={(e) => setName(e.target.value)} />
              </Field>
            </>
          )}
          <OptionsFold open={open} onOpen={setOpen} note={optionsText(form)}>
            <Options form={form} set={set} resources={info.resources} namespaces={sp?.list} namespacesSay={sp?.say} extra={here ? here.extra : false} minutes={info.limits?.minutes} />
          </OptionsFold>
          <Command ctx={ctx} commands={cmd?.commands} problem={cmd?.problem} guessed={cmd?.collector?.guessed} />
          <div className="flex flex-wrap items-center gap-3">
            <Button size="sm" disabled={!!why} why={why} onClick={begin}><Icon.Package size={13} /> {busy ? 'Starting…' : isRunning ? 'Capturing…' : 'Capture now'}</Button>
            {why && !busy && !cmd?.problem && <span className="text-xs text-muted">{why}.</span>}
          </div>
          {failed && <Failed error={sentence(failed)} />}
          <Job job={job} title={mine && mine.src === src ? mine.title : here ? clusterName(here) : ''} onOpen={(id) => onDone?.(id)} now={start?.now} />
        </div>
      )}
    </Panel>
  )
}

// OptionsFold is Fold with its state outside: opening it asks the cluster for its namespaces.
function OptionsFold({ open, onOpen, note, children }) {
  const id = useId()
  return (
    <div>
      <button type="button" aria-expanded={open} aria-controls={id} onClick={() => onOpen(!open)} className="flex w-full items-start gap-2 text-left text-[13px] hover:text-primary">
        <Icon.Chevron size={13} aria-hidden="true" className={`mt-0.5 shrink-0 text-muted transition-transform ${open ? '' : '-rotate-90'}`} />
        <span className="min-w-0 flex-1"><span className="font-medium">Options</span><span className="ml-2 text-muted">{note}</span></span>
      </button>
      <div id={id} hidden={!open} className="pl-5 pt-2.5">{open && children}</div>
    </div>
  )
}
