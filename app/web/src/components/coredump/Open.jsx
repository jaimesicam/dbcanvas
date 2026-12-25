// Open.jsx — getting a core (spec section 3; mockup board "Get a core"): Take a core of a node,
// the cores of my nodes and the mounted ones with the verdict each reached, and the steps of a
// core still being prepared.

import { useEffect, useMemo, useState } from 'react'
import { Icon } from '../Icons.jsx'
import { Button, Card, ConfirmButton, inputCls } from '../ui.jsx'
import { StatusPill } from '../StatusPill.jsx'
import { useDialog } from '../Dialog.jsx'
import { formatBytes } from '../../lib/gdbApi.js'
import { classLabel, CLASS_TONE, clock } from '../../lib/coreModel.js'
import { UploadCore, NeedsClient, CorrectBuild } from './Upload.jsx'
import { PodCore } from './PodCore.jsx'

const HOWS = [
  { id: 'live', title: 'Live core, server keeps running', text: 'The process stops for a few seconds while memory is copied. DBCanvas uses its own core writer: gcore fails on arm64 containers and hangs on a frozen server.' },
  { id: 'abort', title: 'Abort the server now', text: 'SIGABRT: the kernel writes the core and the server dies. VM nodes; containers only where the core lands inside.' },
  { id: 'wait', title: 'Wait for the next crash', text: 'Set the size limits and core_pattern now; collect the core when one appears. VM nodes; containers only where the core lands inside.' },
]

// Armed: what arming changed on a node, what waits for its next restart, the cores caught so
// far, and Stop waiting (corearm.go).
export function Armed({ node, api, onChanged }) {
  const a = node?.armed
  const [busy, setBusy] = useState(false)
  const [msg, setMsg] = useState(null)
  if (!a) return null
  const name = node.label || node.nodeId
  const disarm = async () => {
    setBusy(true)
    setMsg(null)
    try {
      const r = await api.disarm({ stackId: node.stackId, nodeId: node.nodeId })
      setMsg({ tone: 'success', text: (r?.restored || []).join('; ') || 'Put back.' })
      onChanged?.()
    } catch (e) {
      setMsg({ tone: 'danger', text: e.message })
    } finally {
      setBusy(false)
    }
  }
  return (
    <section aria-label={`${name} waits for its next crash`} className={`rounded-lg border px-3 py-2 text-xs ${a.ready ? 'border-primary/40 bg-primary/5' : 'border-warning/50 bg-warning/10'}`}>
      <div className="flex flex-wrap items-center gap-2">
        <StatusPill tone={a.ready ? 'progress' : 'warning'} label={a.ready ? 'armed' : 'armed, not ready'} />
        <span className="text-fg">
          {name} waits for its next crash since {clock(a.since)}{a.checked ? `; last looked ${clock(a.checked)}` : ''}.
        </span>
        {api?.disarm && <Button size="sm" variant="outline" className="ml-auto" onClick={disarm} disabled={busy} why="Working">{busy ? 'Putting back…' : 'Stop waiting'}</Button>}
      </div>
      {(a.changed || []).length > 0 && (
        <ul aria-label="Changed now" className="mt-1 list-disc space-y-0.5 pl-4 text-muted">{a.changed.map((x) => <li key={x}>{x}</li>)}</ul>
      )}
      {(a.pending || []).length > 0 && (
        <ul aria-label="At the next restart" className="mt-1 list-disc space-y-0.5 pl-4 text-muted">{a.pending.map((x) => <li key={x}><b className="font-medium text-fg">At the next restart:</b> {x}</li>)}</ul>
      )}
      {(a.warnings || []).length > 0 && (
        <ul aria-label="Why the next crash may leave no core" className="mt-1 list-disc space-y-0.5 pl-4 text-fg">{a.warnings.map((x) => <li key={x}>{x}</li>)}</ul>
      )}
      {a.restarted && <p className="mt-1 text-muted">{a.restarted}.</p>}
      {a.error && <p className="mt-1 text-muted">Last look failed: {a.error}</p>}
      {(a.caught || []).length > 0 && (
        <ul aria-label="Crash cores caught" className="mt-1 space-y-0.5">
          {a.caught.map((c) => (
            <li key={c.path} className="text-fg">
              <span className="font-mono">{c.path}</span> ({formatBytes(c.bytes)}, {clock(c.at)}){c.collecting ? ': collected into the list' : ''}{c.message ? ` · ${c.message}` : ''}
            </li>
          ))}
        </ul>
      )}
      {msg && <p role={msg.tone === 'danger' ? 'alert' : 'status'} className={`mt-1 ${msg.tone === 'danger' ? 'text-danger' : 'text-fg'}`}>{msg.text}</p>}
    </section>
  )
}

const nodeKey = (n) => `${n.stackId}:${n.nodeId}`

// TakeCore: pick a node and how. A container's abort is refused by the server when its core
// would land outside it; the refusal is shown as the server words it. Abort, and a live core of
// a cluster member, ask for the node's name typed back (spec D4).
export function TakeCore({ nodes, api, onTaken, onByHand }) {
  const [sel, setSel] = useState('')
  const [how, setHow] = useState('live')
  const [busy, setBusy] = useState(false)
  const [msg, setMsg] = useState(null) // { tone, text }
  const [dialog, ask] = useDialog()
  const list = nodes || []
  useEffect(() => { if (!sel && list.length) setSel(nodeKey(list[0])) }, [list.length]) // eslint-disable-line react-hooks/exhaustive-deps
  const node = list.find((n) => nodeKey(n) === sel) || null
  const container = node?.nodeKind === 'container'
  const refusal = (id) => (id === 'abort' ? node?.can?.abort : id === 'live' ? node?.can?.live : id === 'wait' ? (node?.armed ? { ok: false, why: 'Armed already: see below' } : node?.can?.arm) : null)
  useEffect(() => { if (refusal(how)?.ok === false) setHow('live') }, [sel]) // eslint-disable-line react-hooks/exhaustive-deps
  const name = node?.label || node?.nodeId || ''

  const arm = async () => {
    setBusy(true)
    try {
      const r = await api.arm({ stackId: node.stackId, nodeId: node.nodeId })
      setMsg({ tone: 'success', text: `${r?.message || `${name} is armed`}.` })
      onTaken?.(r)
    } catch (e) {
      setMsg({ tone: 'danger', text: e.message })
    } finally {
      setBusy(false)
    }
  }

  const take = async () => {
    if (!node) return
    setMsg(null)
    if (how === 'wait') return arm()
    let confirm = ''
    if (how === 'abort' || node.cluster) {
      confirm = await ask.prompt({
        title: how === 'abort' ? `Abort ${name}?` : `Take a live core of ${name}?`,
        body: how === 'abort'
          ? `The server on ${name} is killed with SIGABRT and the kernel writes its core. Its sessions are dropped. Type the node's name to go ahead.`
          : `${name} is a cluster member. While its memory is copied it does not answer its peers and may be evicted. Type the node's name to go ahead.`,
        label: 'Node name', placeholder: name, confirmLabel: how === 'abort' ? 'Abort and keep the core' : 'Take the core', danger: how === 'abort',
      })
      if (!confirm) return
    }
    setBusy(true)
    try {
      const r = await api.take({ stackId: node.stackId, nodeId: node.nodeId, kind: how, confirm })
      setMsg({ tone: 'success', text: r?.message ? `${name}: ${r.message}.` : `Taking ${how === 'live' ? 'a live core' : 'the core'} of ${name}. It appears in the Cores list once it is collected; Analyse then builds the analysis client for it, with no deploy.` })
      onTaken?.(r)
    } catch (e) {
      setMsg({ tone: 'danger', text: e.message })
    } finally {
      setBusy(false)
    }
  }

  const label = how === 'live' ? `Take a live core of ${name || 'the node'}` : how === 'wait' ? `Prepare ${name || 'the node'} for a crash core` : `Abort ${name || 'the node'} and keep the core`
  return (
    <Card title="Take a core" className="min-w-0 flex-1 basis-[22rem]">
      <div className="space-y-3 text-sm">
        {list.length === 0 ? (
          <p className="text-xs text-muted">No running database node in your stacks. Deploy one, or open a core from a mounted directory below.</p>
        ) : (
          <>
            <label className="block text-xs">
              <span className="mb-1 block text-muted">Node</span>
              <select className={`${inputCls} w-full`} value={sel} onChange={(e) => setSel(e.target.value)}>
                {list.map((n) => (
                  <option key={nodeKey(n)} value={nodeKey(n)}>
                    {[n.stackName, n.label || n.nodeId].filter(Boolean).join(' › ')}{n.nodeKind ? ` · ${n.nodeKind === 'vm' ? 'VM' : 'container'}` : ''}{n.armed ? ' · armed' : ''}
                  </option>
                ))}
              </select>
            </label>
            <div role="radiogroup" aria-label="How to take the core" className="space-y-2">
              {HOWS.map((h) => {
                const no = refusal(h.id)
                const off = no?.ok === false
                return (
                  <button key={h.id} type="button" role="radio" aria-checked={how === h.id} aria-disabled={off}
                    onClick={() => { if (!off) setHow(h.id) }}
                    className={`block w-full rounded-lg border px-3 py-2 text-left transition focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary/40 ${
                      how === h.id ? 'border-primary bg-primary/10' : 'hover:bg-surface2'} ${off ? 'cursor-not-allowed opacity-60' : ''}`}>
                    <span className="flex items-center gap-2 font-medium text-fg">
                      <span aria-hidden="true" className={`inline-flex h-3.5 w-3.5 items-center justify-center rounded-full border ${how === h.id ? 'border-primary' : ''}`}>
                        {how === h.id && <span className="h-1.5 w-1.5 rounded-full bg-primary" />}
                      </span>
                      {h.title}
                      {off && <span className="text-[11px] font-normal text-muted">not offered here</span>}
                    </span>
                    <span className="mt-0.5 block text-xs text-muted">{off && no.why ? no.why : h.text}</span>
                  </button>
                )
              })}
            </div>
            {container && (
              <div role="note" className="rounded-lg border bg-surface2/60 px-3 py-2 text-xs text-muted">
                <b className="text-fg">{name} is a container.</b> A live core works. A crash core is not promised: the host’s{' '}
                <code className="font-mono">core_pattern</code> decides where the kernel writes it. The server checks before an abort and says why when it refuses.
              </div>
            )}
            <p className="text-xs text-muted">
              Also kept: the error log tail, option files, <code className="font-mono">/proc/PID</code> maps, fds and limits, and the journal lines about the core.
            </p>
            <div className="flex flex-wrap items-center gap-3">
              <Button variant={how === 'abort' ? 'danger' : 'primary'} onClick={take} disabled={!node || busy || (how === 'wait' && !!node?.armed)} why={busy ? 'Working' : node?.armed && how === 'wait' ? 'Armed already' : 'Pick a node'}>
                {busy ? 'Asking…' : label}
              </Button>
              {onByHand && <button type="button" onClick={onByHand} className="text-xs text-primary hover:underline">How to do this by hand</button>}
            </div>
            {how === 'wait' && !node?.armed && (
              <p className="text-xs text-muted">
                Raised now: the running server’s core size limit. Written as drop-ins that apply when it next restarts: <code className="font-mono">LimitCORE=infinity</code> for its unit, and <code className="font-mono">core-file</code> for mysqld. On a VM, systemd-coredump’s size limits, or a <code className="font-mono">core_pattern</code> that keeps cores. The node is looked at every 30 s; a new core is collected with the files beside it and the bell says so. Stop waiting puts it all back.
              </p>
            )}
            <Armed node={node} api={api} onChanged={onTaken} />
            {msg && (
              <p role={msg.tone === 'danger' ? 'alert' : 'status'} className={`text-xs ${msg.tone === 'danger' ? 'text-danger' : 'text-fg'}`}>
                {msg.tone === 'danger' ? <><b>Refused:</b> {msg.text}</> : msg.text}
              </p>
            )}
          </>
        )}
        <p className="border-t pt-2 text-xs text-muted">
          The Query Runner can take one at the right moment: add <code className="font-mono">gcore</code> or <code className="font-mono">abort</code> to a run’s evidence and the core lands here.
        </p>
      </div>
      {dialog}
    </Card>
  )
}

const HOW_WORD = { crash: 'crash', live: 'live', abort: 'abort', upload: 'upload', uploaded: 'uploaded' }

// CoresList: every core, with the verdict line its readers reached.
export function CoresList({ cores, error, openId, onOpen, onAnalyse, onRefresh, onRemoveUpload, onCorrect }) {
  const list = cores || []
  return (
    <Card title="Cores" subtitle={`${list.length} · the summary line is the verdict each core’s readers reached`} className="min-w-0 flex-[1.4] basis-[40rem]"
      action={onRefresh && <Button size="sm" variant="ghost" onClick={onRefresh}><Icon.Refresh size={13} /> Look again</Button>}>
      {error && <p className="mb-2 text-xs text-danger">{error}</p>}
      {list.length === 0 ? (
        <p className="text-xs text-muted">No core yet. Take one, or bring one from a node below.</p>
      ) : (
        <div className="-m-4 overflow-x-auto">
          <table className="w-full border-collapse text-xs">
            <caption className="sr-only">Cores</caption>
            <thead>
              <tr className="border-b text-left text-[11px] text-muted">
                <th scope="col" className="px-4 py-2 font-medium">Core</th>
                <th scope="col" className="px-2 py-2 font-medium">What it shows</th>
                <th scope="col" className="px-2 py-2 text-right font-medium">Size</th>
                <th scope="col" className="px-2 py-2 font-medium">Taken</th>
                <th scope="col" className="px-4 py-2 font-medium">State</th>
              </tr>
            </thead>
            <tbody>
              {list.map((c) => {
                // A core can be opened whatever its state: an unprepared one reads with what the
                // analysis client already has, and the Stack tab is today's debugger.
                const ready = c.state === 'ready' || c.state === 'limited' || !c.state
                // An uploaded core no analysis client mounts yet has no gdb to open it in.
                const openable = c.state !== 'preparing' && !(c.upload && !c.stackId)
                const fit = c.upload?.fit
                const noFit = fit?.ok === false && c.state !== 'preparing' && !ready
                return (
                  <tr key={c.id || c.name} className={`border-b align-top last:border-0 ${openId && openId === c.id ? 'bg-primary/10' : ''}`}>
                    {/* systemd-coredump's names run to 90 characters: they break anywhere rather than
                        push the table into a horizontal scroll at 1024 px */}
                    <td className="max-w-[15rem] break-all px-4 py-2">
                      {openable && onOpen ? (
                        <button type="button" onClick={() => onOpen(c)} className="break-all text-left font-mono text-primary hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary/40">{c.name}</button>
                      ) : <span className="break-all font-mono text-fg">{c.name}</span>}
                      <div className="text-muted">{[c.product, c.version].filter(Boolean).join(' ')}</div>
                      <div className="text-muted">{[c.node, c.client === 'hidden' ? null : (c.nodeKind === 'vm' ? 'VM' : c.nodeKind)].filter(Boolean).join(' · ')}{c.how ? <> · <span className="text-fg">{HOW_WORD[c.how] || c.how}</span></> : null}</div>
                      {c.file && c.file !== c.name && <div className="break-normal text-muted">file {c.file}: a core of that name is on this analysis client already</div>}
                      {c.note && c.state === 'new' && <div className="text-muted">{c.note}</div>}
                    </td>
                    <td className="min-w-[10rem] break-words px-2 py-2">
                      {c.verdict?.class && ready && <StatusPill tone={CLASS_TONE[c.verdict.class] || 'muted'} label={classLabel(c.verdict.class)} />}
                      {c.verdict?.line && <div className="mt-0.5 text-fg">{c.verdict.line}</div>}
                      {c.state === 'failed' && c.why && <div className="text-danger">{c.why}</div>}
                      {ready && c.stackId && c.otherBuild && <div className="text-danger">The server program on its analysis client is another build than the one that wrote this core: what the readers say is not reliable.{c.upload ? ' Correct the build.' : ''}</div>}
                      {noFit && <div className="text-fg">{fit.text}</div>}
                      {fit?.ok && fit.standIn && <div className="mt-0.5 text-muted" title={fit.text}>{`${fit.client} stands in for ${fit.server}`}</div>}
                    </td>
                    <td className="whitespace-nowrap px-2 py-2 text-right font-mono">{c.size ? formatBytes(c.size) : ''}</td>
                    <td className="whitespace-nowrap px-2 py-2 font-mono">{c.at ? clock(c.at).slice(0, 5) : ''}</td>
                    <td className="px-4 py-2">
                      {c.state === 'preparing' ? <StatusPill tone="progress" label={`Preparing…${c.progress != null ? ` ${Math.round(c.progress)} %` : ''}`} />
                        : c.state === 'failed' ? (
                          <span className="flex flex-wrap items-center gap-1.5">
                            <StatusPill tone="danger" label="Failed" title={c.why} />
                            {!noFit && <Button size="sm" variant="outline" onClick={() => onAnalyse?.(c)}>Try again</Button>}
                          </span>
                        )
                          : c.state === 'new' ? (
                            <span className="flex flex-wrap items-center gap-1.5">
                              {noFit ? <StatusPill tone="warning" label="No fitting client" title={fit.text} />
                                : <Button size="sm" variant="outline" onClick={() => onAnalyse?.(c)}>Analyse</Button>}
                              {c.upload?.check?.buildIdMatch === false && <span className="block w-full text-danger">binary of another build</span>}
                              {c.upload?.check?.missing?.length > 0 && <span className="block w-full text-warning" title={c.upload.check.missing.join('\n')}>{`${c.upload.check.missing.length} librar${c.upload.check.missing.length === 1 ? 'y' : 'ies'} missing`}</span>}
                            </span>
                          )
                            : (
                              <span className="text-muted" title={c.warnings?.join('\n') || undefined}>
                                Read{c.readers?.done != null ? ` · ${c.readers.done} reader${c.readers.done === 1 ? '' : 's'}` : ''}
                                {c.state === 'limited' && <> · <span className="text-warning">limited</span></>}
                                {c.engine === 'mongodb' && onAnalyse && !c.types && <TypesButton core={c} onAnalyse={onAnalyse} />}
                                {c.engine === 'mongodb' && c.types && <span className="mt-1 block text-muted">with types (reduced debug file)</span>}
                              </span>
                            )}
                      {c.upload && c.state !== 'preparing' && (onCorrect || onRemoveUpload) && (
                        <span className="mt-1 flex flex-wrap items-center gap-1.5">
                          {onCorrect && <Button size="sm" variant="ghost" onClick={() => onCorrect(c)} title="Say the product, version or operating system, and analyse it again">Correct the build</Button>}
                          {onRemoveUpload && <ConfirmButton size="sm" variant="ghost" confirmLabel="Remove?" onConfirm={() => onRemoveUpload(c)} title="Delete the uploaded core from the Docker host">Remove</ConfirmButton>}
                        </span>
                      )}
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      )}
    </Card>
  )
}

// TypesButton: MongoDB cores read symbols-only by default; the readers that need types run once
// the reduced debug file is built, which costs a large download first (MongoDB test 2026-12-22:
// 2.9 GB debug rpm, 7-9 min; the reduced file is about 2 GB on disk).
function TypesButton({ core, onAnalyse }) {
  const [ask, setAsk] = useState(false)
  if (!ask) {
    return <button type="button" onClick={() => setAsk(true)} className="mt-1 block text-primary underline decoration-dotted hover:text-primary/80">Read with types…</button>
  }
  return (
    <span role="group" aria-label="Read with types" className="mt-1 block max-w-[16rem] whitespace-normal text-muted">
      Downloads the server’s debug package (about 3 GB, several minutes) to build a reduced debug file (about 2 GB on the analysis client’s disk), then runs the readers that need types.
      <span className="mt-1 flex gap-1.5">
        <Button size="sm" variant="outline" onClick={() => { setAsk(false); onAnalyse(core, { withTypes: true }) }}>Download and build</Button>
        <Button size="sm" variant="ghost" onClick={() => setAsk(false)}>Cancel</Button>
      </span>
    </span>
  )
}

const STEP = {
  done: { glyph: '✓', word: 'done', cls: 'text-success' },
  running: { glyph: '…', word: 'in progress', cls: 'text-info' },
  todo: { glyph: '·', word: 'to do', cls: 'text-muted' },
  failed: { glyph: '✕', word: 'failed', cls: 'text-danger' },
  warn: { glyph: '!', word: 'done, with a warning', cls: 'text-warning' },
}

// Preparing: the analysis client built from the core (spec G12), step by step.
export function Preparing({ core }) {
  if (!core?.steps?.length) return null
  return (
    <Card title={<>Preparing <span className="font-mono">{core.name}</span></>} subtitle="No stack to deploy: the analysis client is built from the core." className="min-w-0 flex-1">
      <ol className="space-y-2 text-xs">
        {core.steps.map((s, i) => {
          const k = STEP[s.state] || STEP.todo
          return (
            <li key={i} className="flex gap-2">
              <span aria-hidden="true" className={`w-3 shrink-0 text-center font-mono ${k.cls}`}>{k.glyph}</span>
              <span>
                <span className="font-medium text-fg">{s.title}</span> <span className="sr-only">({k.word})</span>
                {s.text && <span className="block text-muted">{s.text}</span>}
              </span>
            </li>
          )
        })}
      </ol>
    </Card>
  )
}

export function WhatACoreTells() {
  const rows = [
    ['With debug symbols', 'everything: sessions, statements, locks, engine and cluster state.'],
    ['Without them', 'still: threads, stacks by function name, system calls and their files and peers, mutex owners, the wait graph between threads. Readers that need types say so and stay off.'],
    ['Buffer pool left out', 'the default. Row contents and page data are absent; lock and transaction structures are present.'],
    ['Truncated core', 'readers run on what is there and report which addresses were missing.'],
    ['Never in a core', 'the wall clock, the kernel’s view (why a system call is slow), other processes, data on disk.'],
  ]
  return (
    <Card title="What you get depends on what is in the core" className="min-w-0 flex-1">
      <dl className="grid grid-cols-[minmax(8rem,max-content)_minmax(0,1fr)] gap-x-4 gap-y-1.5 text-xs">
        {rows.map(([a, b]) => <div key={a} className="contents"><dt className="font-medium text-fg">{a}</dt><dd className="text-muted">{b}</dd></div>)}
      </dl>
    </Card>
  )
}

// CoresHome: the Open view, put together.
// pod is a database in a Kubernetes pod to take a core of ({ namespace, name, container, engine,
// process }), sent by Kubernetes States.
export function CoresHome({ data, error, api, openId, onOpen, onRefresh, onByHand, pod = null, onPodDone }) {
  const preparing = useMemo(() => (data?.cores || []).filter((c) => c.state === 'preparing' && c.steps?.length), [data])
  const [uploading, setUploading] = useState(false)
  const [need, setNeed] = useState(null) // Analyse on an uploaded core that needs an analysis client
  const [removeErr, setRemoveErr] = useState('')
  const [correct, setCorrect] = useState(null) // the uploaded core whose build is being corrected
  const analyse = async (c, opts) => {
    setNeed(null); setRemoveErr('')
    if (!c) { onRefresh?.(); return }
    try { await api.analyse(c.id, opts); onRefresh?.() } catch (e) {
      // the list says the state; an uploaded core may first need its analysis client
      if (e?.data?.needsClient) setNeed({ ...e.data, error: e.message })
      else { setRemoveErr(e.message); onRefresh?.() }
    }
  }
  const removeUpload = async (c) => {
    setRemoveErr('')
    try { await api.removeUpload(c.upload.id); onRefresh?.() } catch (e) { setRemoveErr(e.message) }
  }
  return (
    <div className="space-y-3">
      {api?.uploads && (
        <div className="flex flex-wrap items-center justify-end gap-2">
          <span className="mr-auto text-xs text-muted">Take a core of a node here, or open one from another server.</span>
          <Button variant="outline" aria-expanded={uploading} onClick={() => setUploading((v) => !v)}>Upload a core</Button>
        </div>
      )}
      {pod && <PodCore pod={pod} onUpload={api?.uploads ? () => setUploading(true) : undefined} onClose={onPodDone} />}
      {uploading && <UploadCore api={api} onDone={() => onRefresh?.()} onClose={() => setUploading(false)} />}
      {correct && <CorrectBuild key={correct.id} core={correct} api={api} onAnalyse={analyse} onClose={() => setCorrect(null)} />}
      {need && <NeedsClient need={need} onClose={() => setNeed(null)} />}
      {removeErr && <p role="alert" className="text-xs text-danger">{removeErr}</p>}
      <div className="flex flex-wrap items-start gap-3">
        <TakeCore nodes={data?.nodes} api={api} onTaken={onRefresh} onByHand={onByHand} />
        <CoresList cores={data?.cores} error={error} openId={openId} onOpen={onOpen} onAnalyse={analyse} onRefresh={onRefresh} onRemoveUpload={api?.removeUpload ? removeUpload : undefined}
          onCorrect={api?.correctUpload ? setCorrect : undefined} />
      </div>
      {api?.clients && <AnalysisClients api={api} data={data} onChanged={onRefresh} />}
      <div className="flex flex-wrap items-start gap-3">
        {preparing.map((c) => <Preparing key={c.id} core={c} />)}
        <WhatACoreTells />
      </div>
    </div>
  )
}

const CLIENT_TONE = { ready: 'success', building: 'progress', failed: 'danger', removed: 'muted' }

// clientAction is what Remove and Rebuild send: "drop its downloads" ticked for the client adds
// dropCache=1 (the smoke checks the request).
export function clientAction(api, h, what, drop) {
  const dropCache = !!(drop && drop[h.nodeId])
  return what === 'rebuild' ? api.rebuildClient(h.stackId, h.nodeId, dropCache) : api.removeClient(h.stackId, h.nodeId, dropCache)
}

// memoryGB: a client's limit as the settings page writes it ("8 GB", "5.5 GB").
export const memoryGB = (mb) => `${Math.round(mb / 102.4) / 10} GB`

// clientBlocked: why Remove and Rebuild wait on a client, or ''.
export function clientBlocked(h) {
  if (h.readers) return 'Readers are running on one of its cores: Remove and Rebuild wait until they end (or cancel them)'
  if (h.state === 'building') return 'It is being built: Remove and Rebuild wait until its build step ends'
  return ''
}

// AnalysisClients: the hidden analysis clients Analyse built (one per stack and build), which the
// designer does not show, with Remove and Rebuild. Both are refused while readers run on one of
// its cores, and are disabled here with the reason shown: the list is read again every few
// seconds while a client is busy, so they come back when the readers end (retest 5: the buttons
// stayed live while the first readers ran). "drop its downloads" also deletes the packages its
// build downloaded, so the next build fetches them again (to check a proxy or a mirror).
export function AnalysisClients({ api, data, onChanged, initial }) {
  const [clients, setClients] = useState(initial ?? null)
  const [err, setErr] = useState('')
  const [drop, setDrop] = useState({})
  const [busy, setBusy] = useState('')
  const load = () => api.clients().then(setClients).catch((e) => { setClients([]); setErr(e.message) })
  useEffect(() => { load() }, [api, data]) // eslint-disable-line react-hooks/exhaustive-deps
  const anyBusy = (clients || []).some((h) => clientBlocked(h))
  useEffect(() => {
    const t = setInterval(load, anyBusy ? 4000 : 15000)
    return () => clearInterval(t)
  }, [api, anyBusy]) // eslint-disable-line react-hooks/exhaustive-deps
  const act = async (h, what) => {
    setErr(''); setBusy(h.nodeId)
    try {
      await clientAction(api, h, what, drop)
      await load(); onChanged?.()
    } catch (e) { setErr(e.message) } finally { setBusy('') }
  }
  if (!clients || clients.length === 0) return err ? <p role="alert" className="text-xs text-danger">{err}</p> : null
  return (
    <Card title="Analysis clients" subtitle="built by Analyse, one per stack and build; not in the designer">
      {err && <p role="alert" className="mb-2 text-xs text-danger">{err}</p>}
      <ul className="divide-y text-xs">
        {clients.map((h) => {
          const blocked = clientBlocked(h)
          return (
            <li key={`${h.stackId}:${h.nodeId}`} className="flex flex-wrap items-center gap-x-3 gap-y-1 py-2">
              <StatusPill tone={CLIENT_TONE[h.state] || 'muted'} label={h.state} />
              <span className="font-mono text-fg">{h.nodeId}</span>
              <span className="text-muted">{h.stackName} · {[h.key?.product, h.key?.version, `${h.key?.os || ''} ${h.key?.osVersion || ''}`.trim(), h.key?.arch].filter(Boolean).join(' · ')}</span>
              {h.memoryMB > 0 && !h.removed && <span className="text-muted">{memoryGB(h.memoryMB)} of memory</span>}
              <span className="text-muted">{h.cores?.length ? `${h.cores.length} core${h.cores.length === 1 ? '' : 's'}` : 'no core linked'}</span>
              <span className="min-w-0 flex-1 basis-64 break-words text-muted">{h.removed ? `removed: ${h.removed}` : h.why || h.step?.detail || ''}</span>
              <label className="flex items-center gap-1 text-muted" title="Also delete the packages downloaded for this build, so the next build downloads them again">
                <input type="checkbox" checked={!!drop[h.nodeId]} onChange={(e) => setDrop((d) => ({ ...d, [h.nodeId]: e.target.checked }))} /> drop its downloads
              </label>
              <ConfirmButton size="sm" variant="outline" confirmLabel="Rebuild?" disabled={!!blocked || busy === h.nodeId}
                title={blocked || 'Discard it and build a new one for the same build now'} onConfirm={() => act(h, 'rebuild')}>Rebuild</ConfirmButton>
              {h.state !== 'removed' && (
                <ConfirmButton size="sm" variant="ghost" confirmLabel="Remove?" disabled={!!blocked || busy === h.nodeId}
                  title={blocked || 'Remove it; its readers’ results stay, and Analyse builds it again'} onConfirm={() => act(h, 'remove')}>Remove</ConfirmButton>
              )}
              {blocked && <span role="note" className="basis-full text-muted">{blocked}</span>}
            </li>
          )
        })}
      </ul>
    </Card>
  )
}
