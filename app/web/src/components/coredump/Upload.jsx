// Upload.jsx — Upload a core (spec section 3, "From elsewhere"; app/coreupload.go): the
// collector's bundle, or a core and its binary, sent in resumable pieces; then the server's
// unpacking and check, and what the check found (build ids, missing libraries, the build the
// analysis client needs). The core then appears in the Cores list.

import { useEffect, useRef, useState } from 'react'
import { Button, Card, inputCls } from '../ui.jsx'
import { formatBytes } from '../../lib/gdbApi.js'
import { uploadCore, uploadKey } from '../../lib/coreUpload.js'
import { analysisClientProps } from '../../lib/gdbApi.js'
import { sendHandoff } from '../../lib/handoff.js'
import { stackApi } from '../../lib/stackApi.js'

const PRODUCTS = [['', 'Detect'], ['ps', 'Percona Server for MySQL'], ['pxc', 'Percona XtraDB Cluster'], ['ppg', 'PostgreSQL (Percona)'], ['psmdb', 'Percona Server for MongoDB'], ['valkey', 'Percona Valkey']]
const NO_FIELDS = { product: '', version: '', os: '', osVersion: '' }
const STEP_WORD = { receiving: 'Sending', queued: 'Waiting', unpacking: 'Unpacking', checking: 'Checking', placing: 'Copying to the analyzer’s directory', done: 'Done', failed: 'Failed' }
const COLLECT = 'sudo ./dbcanvas-core-collect.sh --core /path/to/core    # or --take for a live core'

function Bar({ pct, label }) {
  const v = Math.max(0, Math.min(100, Math.round(pct || 0)))
  return (
    <div>
      <div role="progressbar" aria-valuemin={0} aria-valuemax={100} aria-valuenow={v} aria-label={label} className="h-2 overflow-hidden rounded-full bg-surface2">
        <div className="h-full rounded-full bg-primary transition-[width]" style={{ width: `${v}%` }} />
      </div>
    </div>
  )
}

function FilePick({ label, hint, accept, file, onPick, multiple }) {
  return (
    <label className="block text-xs">
      <span className="mb-1 block font-medium text-fg">{label}</span>
      <input type="file" accept={accept} multiple={multiple} onChange={(e) => onPick(multiple ? [...e.target.files] : e.target.files[0] || null)}
        className="block w-full text-xs text-muted file:mr-2 file:rounded-md file:border file:bg-surface file:px-2 file:py-1 file:text-xs file:text-fg" />
      {file && !multiple && <span className="mt-0.5 block font-mono text-muted">{file.name} · {formatBytes(file.size)}</span>}
      {hint && <span className="mt-0.5 block text-muted">{hint}</span>}
    </label>
  )
}

// SameSystem: why the operating system of the server matters, and what stands in for what.
export function SameSystem({ className = '' }) {
  return (
    <p className={`text-xs text-muted ${className}`}>
      <b className="text-fg">A core is best read on the operating system, the release and the CPU architecture of the server that wrote it.</b>{' '}
      gdb needs the very program that ran, the libraries it had loaded and the debug packages built with them, and each release has its own. So the
      analysis client is built from DBCanvas’s image of that system. For RHEL, Rocky Linux, AlmaLinux and CentOS Stream it is Oracle Linux of the same
      major version, which installs the same database packages. The build ids say whether the files are the right ones.
    </p>
  )
}

// BuildFields: product, version, OS and release, each "Detect" unless said. The systems, and the
// releases of each, are the ones a client can be built for (GET /api/gdb/uploads, `systems`).
export function BuildFields({ fields, onChange, systems = [] }) {
  const set = (o) => onChange({ ...fields, ...o })
  const sys = systems.find((s) => s.id === fields.os)
  return (
    <div className="grid gap-2 sm:grid-cols-4">
      <label>Product<select className={`${inputCls} mt-1 w-full`} value={fields.product} onChange={(e) => set({ product: e.target.value })}>
        {PRODUCTS.map(([v, t]) => <option key={v} value={v}>{t}</option>)}</select></label>
      <label>Version<input className={`${inputCls} mt-1 w-full font-mono`} placeholder="Detect, or 8.4.13-13.1" value={fields.version} onChange={(e) => set({ version: e.target.value.trim() })} /></label>
      <label>OS of the server<select className={`${inputCls} mt-1 w-full`} value={fields.os}
        onChange={(e) => { const n = systems.find((s) => s.id === e.target.value); set({ os: e.target.value, osVersion: n?.versions.includes(fields.osVersion) ? fields.osVersion : '' }) }}>
        <option value="">Detect</option>
        {systems.map((s) => <option key={s.id} value={s.id}>{s.label}</option>)}</select></label>
      <label>OS version<select className={`${inputCls} mt-1 w-full`} value={fields.osVersion} disabled={!sys} onChange={(e) => set({ osVersion: e.target.value })}>
        <option value="">Detect</option>
        {(sys?.versions || []).map((v) => <option key={v} value={v}>{v}</option>)}</select></label>
    </div>
  )
}

// CorrectBuild: an uploaded core whose analysis client could not be built, or was built for the
// wrong server: say the build and analyse it again, without uploading it again.
export function CorrectBuild({ core, api, onAnalyse, onClose, initialSystems }) {
  const [up, setUp] = useState(core.upload || {})
  const b = up.build || {}
  const [fields, setFields] = useState({ ...NO_FIELDS, ...(up.fields || {}) })
  const [systems, setSystems] = useState(initialSystems || [])
  const [busy, setBusy] = useState(false)
  const [msg, setMsg] = useState('')
  useEffect(() => {
    let live = true
    api.uploads?.().then((r) => { if (live && r?.systems) setSystems(r.systems) }).catch(() => {})
    return () => { live = false }
  }, [api])
  const go = async () => {
    setBusy(true); setMsg('')
    try {
      const r = await api.correctUpload(up.id, { product: fields.product, version: fields.version, os: fields.os, osVersion: fields.osVersion })
      setUp((u) => ({ ...u, build: r.build, fit: r.fit, fields: r.fields }))
      if (r?.fit?.ok === false) { setMsg(r.fit.text); onAnalyse?.(null); return }
      await onAnalyse?.({ ...core, id: r.coreId })
      onClose?.()
    } catch (e) { setMsg(e.message) } finally { setBusy(false) }
  }
  return (
    <Card title={<>Correct the build of <span className="font-mono">{core.file || core.name}</span></>} className="min-w-0 basis-full"
      subtitle="The core stays where it is. What was read with the other build is dropped."
      action={onClose && <Button size="sm" variant="ghost" onClick={onClose} disabled={busy}>Close</Button>}>
      <div className="space-y-3 text-xs">
        {core.state === 'failed' && core.why && <p className="break-words"><b className="text-danger">It failed:</b> {core.why}</p>}
        <p className="text-muted">
          Now: <b className="text-fg">{`${PRODUCT_LABEL[b.product] || b.product || 'product unknown'} ${b.version || b.major || '(version unknown)'}`}</b>
          {up.fit?.server ? ` from ${up.fit.server}` : ', operating system unknown'}{b.arch ? `, ${b.arch}` : ''}. Leave what is right on Detect.
        </p>
        <BuildFields fields={fields} onChange={setFields} systems={systems} />
        <SameSystem />
        {msg && <p role="alert" className="text-danger">{msg}</p>}
        <Button size="sm" onClick={go} disabled={busy} why="Working">{busy ? 'Working…' : 'Analyse with this build'}</Button>
      </div>
    </Card>
  )
}

// UploadCore: pick, send, follow the server's job, show the check.
export function UploadCore({ api, onDone, onClose }) {
  const [mode, setMode] = useState('bundle')
  const [files, setFiles] = useState({ bundle: null, core: null, binary: null, libs: null, options: [] })
  const [fields, setFields] = useState(NO_FIELDS)
  const [systems, setSystems] = useState([])
  const [phase, setPhase] = useState('pick') // pick | sending | server | done | failed
  const [sent, setSent] = useState([0, 0])
  const [rec, setRec] = useState(null)
  const [err, setErr] = useState('')
  const [pending, setPending] = useState([])
  const [limit, setLimit] = useState(0)
  const ctl = useRef(null)
  const idRef = useRef('')

  useEffect(() => {
    let live = true
    api.uploads?.().then((r) => {
      if (!live) return
      setLimit(r?.limit || 0)
      setSystems(r?.systems || [])
      setPending((r?.uploads || []).filter((u) => u.state === 'receiving' || u.state === 'failed'))
    }).catch(() => {})
    return () => { live = false; ctl.current?.abort() }
  }, [api])

  // Follow the server's job until it is done or failed.
  useEffect(() => {
    if (phase !== 'server' || !rec?.id) return undefined
    let live = true
    const t = setInterval(async () => {
      try {
        const r = await api.upload(rec.id)
        if (!live) return
        setRec(r)
        if (r.state === 'done') { setPhase('done'); onDone?.(r) }
        if (r.state === 'failed') { setPhase('failed'); setErr(r.error || 'The upload failed.') }
      } catch (e) { if (live && e.status === 404) { setPhase('failed'); setErr('The upload was removed.') } }
    }, 1000)
    return () => { live = false; clearInterval(t) }
  }, [phase, rec?.id]) // eslint-disable-line react-hooks/exhaustive-deps

  const chosen = mode === 'bundle'
    ? [files.bundle && { part: 'bundle', file: files.bundle }].filter(Boolean)
    : [...files.options.map((f) => ({ part: 'options', file: f })), files.libs && { part: 'libs', file: files.libs },
        files.binary && { part: 'binary', file: files.binary }, files.core && { part: 'core', file: files.core }].filter(Boolean)
  const size = chosen.reduce((n, f) => n + f.file.size, 0)
  const ready = mode === 'bundle' ? !!files.bundle : !!(files.core && files.binary)
  const tooBig = limit > 0 && size > limit
  const empty = chosen.some((f) => f.file.size === 0)
  // An unfinished upload of the same files can go on from what arrived.
  const resumable = pending.find((u) => u.state === 'receiving' && chosen.length > 0 &&
    chosen.every((f) => !u.names?.[uploadKey(f.part, f.file.name)] || u.names[uploadKey(f.part, f.file.name)] === f.file.name.split(/[\\/]/).pop()) &&
    chosen.some((f) => u.names?.[uploadKey(f.part, f.file.name)]))

  const start = async (resume) => {
    setErr(''); setPhase('sending'); setSent([0, size])
    ctl.current = new AbortController()
    try {
      const r = await uploadCore({
        files: chosen, fields, resume, signal: ctl.current.signal, status: api.upload,
        onId: (id) => { idRef.current = id }, onProgress: (a, b) => setSent([a, b]),
      })
      setRec(r); setPhase('server')
    } catch (e) {
      if (e.aborted) { setPhase('pick'); return }
      setErr(e.message); setPhase('failed')
    }
  }
  const cancel = async () => {
    ctl.current?.abort()
    const id = idRef.current || rec?.id
    if (id) { try { await api.removeUpload(id) } catch { /* gone already */ } }
    idRef.current = ''; setRec(null); setPhase('pick')
  }
  const forget = async (u) => {
    try { await api.removeUpload(u.id) } catch { /* gone */ }
    setPending((p) => p.filter((x) => x.id !== u.id))
  }

  const busy = phase === 'sending' || phase === 'server'
  return (
    <Card title="Upload a core" subtitle="A core from another server, one DBCanvas does not run: the collector’s bundle, or the core and its binary."
      className="min-w-0 basis-full" action={onClose && <Button size="sm" variant="ghost" onClick={onClose} disabled={phase === 'sending'}>Close</Button>}>
      <div className="space-y-3 text-sm">
        {(phase === 'pick' || phase === 'failed') && (
          <>
            <div role="radiogroup" aria-label="What to upload" className="flex flex-wrap gap-2">
              {[['bundle', 'Collector bundle'], ['pair', 'Core and binary']].map(([id, t]) => (
                <button key={id} type="button" role="radio" aria-checked={mode === id} onClick={() => setMode(id)}
                  className={`rounded-lg border px-3 py-1.5 text-xs font-medium focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary/40 ${mode === id ? 'border-primary bg-primary/10 text-fg' : 'text-muted hover:bg-surface2'}`}>{t}</button>
              ))}
            </div>
            {mode === 'bundle' ? (
              <div className="grid gap-3 md:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]">
                <FilePick label="Bundle" accept=".zst,.gz,.tgz,.tar" file={files.bundle} onPick={(f) => setFiles({ ...files, bundle: f })}
                  hint="core-bundle-<host>-<time>.tar.zst (or .tar.gz), as the collector made it: the core, the server binary and its libraries, build ids, and the files beside the core." />
                <div className="rounded-lg border bg-surface2/60 px-3 py-2 text-xs text-muted">
                  On the database host, as root (the collector is in the kit, under By hand):
                  <code className="mt-1 block break-all font-mono text-fg">{COLLECT}</code>
                  The last line it prints names the bundle. Option files are masked; the core itself holds whatever the server had in memory.
                </div>
              </div>
            ) : (
              <div className="grid gap-3 md:grid-cols-2">
                <FilePick label="Core" file={files.core} onPick={(f) => setFiles({ ...files, core: f })} hint="The core file; .zst or .gz is unpacked." />
                <FilePick label="Server binary" file={files.binary} onPick={(f) => setFiles({ ...files, binary: f })} hint="mysqld, postgres, mongod or valkey-server from the host that crashed: its build id is checked against the core." />
                <FilePick label="Libraries (optional)" accept=".zst,.gz,.tgz,.tar" file={files.libs} onPick={(f) => setFiles({ ...files, libs: f })} hint="A tarball of what ldd lists for the binary, as a tree or flat. Without it, frames in libraries show as addresses." />
                <FilePick label="Option files (optional)" multiple file={null} onPick={(fs) => setFiles({ ...files, options: fs })}
                  hint={files.options.length ? files.options.map((f) => f.name).join(', ') + ' · masked on arrival' : 'my.cnf, postgresql.conf, mongod.conf…: passwords in them are masked on arrival.'} />
              </div>
            )}
            <SameSystem />
            <details className="rounded-lg border px-3 py-2 text-xs">
              <summary className="cursor-pointer text-muted">The build, when the bundle cannot say it</summary>
              <div className="mt-2"><BuildFields fields={fields} onChange={setFields} systems={systems} /></div>
              <p className="mt-2 text-muted">The debug packages are per build: an el8 and an el9 build of one version are different binaries. It can also be corrected after the upload.</p>
            </details>
            <div className="flex flex-wrap items-center gap-3">
              <Button onClick={() => start(null)} disabled={!ready || tooBig || empty} why={tooBig ? 'Larger than the upload limit' : empty ? 'A file is empty' : mode === 'bundle' ? 'Pick the bundle' : 'Pick the core and the binary'}>
                Upload{size ? ` ${formatBytes(size)}` : ''}
              </Button>
              {resumable && <Button variant="outline" onClick={() => start(resumable)}>Resume the unfinished upload</Button>}
              {limit > 0 && <span className="text-xs text-muted">At most {formatBytes(limit)} (CORE_UPLOAD_MAX_BYTES).</span>}
            </div>
            {tooBig && <p role="alert" className="text-xs text-danger">{formatBytes(size)} is more than the upload limit of {formatBytes(limit)}.</p>}
            {phase === 'failed' && err && <p role="alert" className="text-xs text-danger"><b>Not uploaded:</b> {err}</p>}
            {phase === 'failed' && rec?.check && <UploadResult rec={rec} />}
            {pending.length > 0 && (
              <div className="space-y-1 border-t pt-2 text-xs">
                <div className="font-medium text-muted">Unfinished uploads</div>
                {pending.map((u) => (
                  <div key={u.id} className="flex flex-wrap items-center gap-2">
                    <span className="font-mono">{Object.values(u.names || {}).join(', ') || u.id}</span>
                    <span className="text-muted">{formatBytes(Object.values(u.received || {}).reduce((a, b) => a + b, 0))} received · {u.state === 'failed' ? `failed: ${u.error || ''}` : 'pick the same files to resume'}</span>
                    <Button size="sm" variant="ghost" onClick={() => forget(u)}>Remove</Button>
                  </div>
                ))}
              </div>
            )}
          </>
        )}
        {phase === 'sending' && (
          <div className="space-y-2" role="status">
            <div className="flex justify-between text-xs"><span>Sending: {formatBytes(sent[0])} of {formatBytes(sent[1])}</span><span className="font-mono">{sent[1] ? Math.floor((sent[0] * 100) / sent[1]) : 0} %</span></div>
            <Bar pct={sent[1] ? (sent[0] * 100) / sent[1] : 0} label="Sent" />
            <p className="text-xs text-muted">Sent in pieces: a dropped connection is retried from the last piece. Keep this page open until it is sent.</p>
            <Button size="sm" variant="ghost" onClick={cancel}>Cancel</Button>
          </div>
        )}
        {phase === 'server' && (
          <div className="space-y-2" role="status">
            <div className="flex justify-between text-xs"><span>{rec?.step || STEP_WORD[rec?.state] || 'Working'}</span><span className="font-mono">{rec?.progress ?? 0} %</span></div>
            <Bar pct={rec?.progress} label={rec?.step || 'Working'} />
            <p className="text-xs text-muted">The upload arrived. The server unpacks it, checks the core against the binary and the libraries, masks the option files and copies it to the analyzer’s directory; it goes on if you leave this page.</p>
            {rec?.state !== 'placing' && <Button size="sm" variant="ghost" onClick={cancel}>Cancel</Button>}
          </div>
        )}
        {phase === 'done' && rec && (
          <>
            <UploadResult rec={rec} />
            <div className="flex gap-2">
              <Button size="sm" variant="outline" onClick={() => { setRec(null); setPhase('pick'); setFiles({ bundle: null, core: null, binary: null, libs: null, options: [] }) }}>Upload another</Button>
            </div>
          </>
        )}
      </div>
    </Card>
  )
}

const PRODUCT_LABEL = { ps: 'Percona Server', pxc: 'PXC', ppg: 'PostgreSQL', psmdb: 'Percona Server for MongoDB', valkey: 'Valkey' }

// UploadResult: what the check found.
export function UploadResult({ rec }) {
  const c = rec?.check
  if (!c) return null
  const b = rec.build || {}
  const match = c.buildIdMatch
  const line = (ok, text) => (
    <li className="flex gap-2"><span aria-hidden="true" className={`w-3 shrink-0 text-center font-mono ${ok === true ? 'text-success' : ok === false ? 'text-danger' : 'text-warning'}`}>{ok === true ? '✓' : ok === false ? '✕' : '!'}</span><span>{text}</span></li>
  )
  return (
    <div className="space-y-2 rounded-lg border px-3 py-2 text-xs">
      <div className="text-sm">
        <span className="font-mono font-medium text-fg">{c.core}</span>{' '}
        <span className="text-muted">{formatBytes(c.bytes)}{c.arch ? ` · ${c.arch}` : ''}{c.signal ? ` · ${c.signal}` : ''}{rec.host ? ` · from ${rec.host}` : ''}</span>
      </div>
      <ul className="space-y-1">
        {line(!c.truncated, c.truncated ? `Truncated: ${formatBytes(c.missingBytes || 0)} missing from its end. Readers run on what is there.` : 'The core is complete.')}
        {match === true && line(true, <>The binary is the one that wrote this core (build id <span className="font-mono">{String(c.binaryBuildId || '').slice(0, 12)}</span>).</>)}
        {match === false && line(false, <>The binary is <b>not</b> the one that wrote this core: the core has build <span className="font-mono">{String(c.coreBuildId || '').slice(0, 12)}</span>, the binary <span className="font-mono">{String(c.binaryBuildId || '').slice(0, 12)}</span>. Upload the binary from the host that crashed.</>)}
        {match == null && line(null, c.binary ? 'The build id could not be compared (the core holds no copy of the binary’s headers).' : 'No server binary came with the core: the analysis client installs the package’s, so the version has to be exact.')}
        {line(c.missing?.length ? null : true, c.missing?.length
          ? <>{`${c.libraries} of ${c.objects} mapped files uploaded; missing:`}
              <details className="mt-0.5"><summary className="cursor-pointer text-muted">{`${c.missing.length} librar${c.missing.length === 1 ? 'y' : 'ies'}`}</summary>
                <ul className="mt-1 font-mono text-muted">{c.missing.map((m) => <li key={m} className="break-all">{m}</li>)}</ul></details></>
          : `All ${c.objects} mapped files were uploaded.`)}
        {(c.mismatched || []).filter((m) => !m.startsWith(c.exe + ':')).map((m) => <li key={m} className="ml-5 text-danger">{m}</li>)}
        {line(true, rec.masked ? `${rec.masked} value${rec.masked === 1 ? '' : 's'} masked in the option files and the command line beside the core.` : 'Nothing to mask beside the core.')}
      </ul>
      <p>
        {rec.fit?.ok === false ? 'Server' : 'Analysis client'}: <b>{`${PRODUCT_LABEL[b.product] || b.product || 'product unknown'} ${b.version || b.major || '(version unknown)'}`}</b>
        {` on ${(rec.fit?.ok === false ? rec.fit.server : rec.fit?.client) || (b.os ? `${b.os} ${b.osVersion || ''}`.trim() : '(OS unknown)')}${b.arch ? ` (${b.arch})` : ''}.`}
        {' '}<span className="text-muted">In <span className="font-mono">{b.coreDir}</span>.</span>
      </p>
      {(rec.notes || []).length > 0 && <ul className="list-disc pl-5 text-muted">{rec.notes.map((n) => <li key={n}>{n}</li>)}</ul>}
      {rec.fit?.text && <p className={rec.fit.ok ? 'text-muted' : 'text-warning'}>{rec.fit.text}</p>}
      {rec.state === 'done' && rec.fit?.ok === false && <p className="text-muted">It is in the Cores list, where <b className="text-fg">Correct the build</b> changes this.</p>}
      {rec.state === 'done' && rec.fit?.ok !== false && <p className="text-muted">It is in the Cores list. <b className="text-fg">Analyse</b> prepares an analysis client for it.</p>}
    </div>
  )
}

// NeedsClient: Analyse on an uploaded core that no analysis client mounts yet, before the client
// is built automatically: add a Linux Client for it to a stack.
export function NeedsClient({ need, onClose }) {
  const [stacks, setStacks] = useState([])
  const [sel, setSel] = useState('')
  useEffect(() => {
    stackApi.list().then((r) => {
      const l = Array.isArray(r) ? r : r?.stacks || []
      setStacks(l); if (l.length) setSel(String(l[0].id))
    }).catch(() => {})
  }, [])
  const add = () => {
    sendHandoff(`dbcanvas.addNode.${sel}`, JSON.stringify({ type: 'linuxclient', extra: analysisClientProps(need.where) }))
    location.hash = `stacks/${sel}`
  }
  return (
    <div role="alert" className="space-y-2 rounded-lg border border-warning/40 bg-warning/10 px-3 py-2 text-xs">
      <p>{need.error}</p>
      {need.where && (
        <div className="flex flex-wrap items-center gap-2">
          <select aria-label="Stack" className={inputCls} value={sel} onChange={(e) => setSel(e.target.value)}>
            {stacks.map((s) => <option key={s.id} value={s.id}>{s.name}</option>)}
          </select>
          <Button size="sm" onClick={add} disabled={!sel} why="Create a stack first">Add the analysis client to this stack</Button>
          {onClose && <Button size="sm" variant="ghost" onClick={onClose}>Close</Button>}
        </div>
      )}
    </div>
  )
}
