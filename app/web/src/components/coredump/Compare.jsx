// Compare.jsx — two cores of one engine side by side (spec section 10; mockup board "What was
// happening": the "Compare with another core" button). Choose a core of the same engine, then
// read what changed: summary sentences whose evidence links go to that reader's changes, the
// roots of the wait graph that persisted, appeared or resolved, and each reader's changes.
// GET /api/gdb/cores/{core}/compare?with= (corecompare.go) does the comparing.

import { useEffect, useRef, useState } from 'react'
import { Button } from '../ui.jsx'
import { StatusPill } from '../StatusPill.jsx'
import { clock } from '../../lib/coreModel.js'

const LINE_TONE = { bad: 'danger', warn: 'warning', ok: 'success', info: 'info' }
const LINE_WORD = { bad: 'Hang', warn: 'Note', ok: 'Resolved', info: 'Context' }

// What each kind of change is called, and its tone.
export const CHANGE_KIND = {
  still_waiting: ['warning', 'still waiting'],
  stuck: ['danger', 'stuck'],
  went_back: ['warning', 'went back'],
  advanced: ['success', 'advanced'],
  ahead: ['info', 'ahead'],
  behind: ['info', 'behind'],
  same: ['muted', 'same'],
  new_wait: ['warning', 'new wait'],
  wait_ended: ['success', 'wait ended'],
  appeared: ['info', 'appeared'],
  gone: ['muted', 'gone'],
  moved: ['primary', 'moved'],
  differs: ['muted', 'differs'],
  changed: ['muted', 'changed'],
}

export const cmpAnchor = (rid) => `core-cmp-${String(rid).replace(/[^A-Za-z0-9_-]/g, '-')}`

// ComparePicker: the cores of the same engine, this one left out; one is chosen with a radio.
export function ComparePicker({ cores, current, engine, onCompare, onCancel, error }) {
  const list = (cores || []).filter((c) => c.id !== current && (!engine || engine === 'any' || c.engine === engine))
  const [pick, setPick] = useState('')
  return (
    <section aria-labelledby="core-cmp-pick" className="ui-card rounded-xl border bg-surface">
      <div className="ui-card-head flex flex-wrap items-center gap-2 border-b px-4 py-2.5">
        <h3 id="core-cmp-pick" className="text-sm font-semibold text-fg">Compare with another core</h3>
        <span className="text-[11px] text-muted">{engine && engine !== 'any' ? `cores of ${engine} only` : 'cores of the same engine'}; the earlier is read first</span>
      </div>
      {error && <p className="px-4 py-2 text-xs text-danger" role="alert">{error}</p>}
      {cores === null ? <p className="px-4 py-3 text-xs text-muted" role="status">Listing the cores…</p>
        : list.length === 0 ? (
          <p className="px-4 py-3 text-xs text-muted">No other core of this engine is on an analysis client. Take another core of the same server (Cores, Take a core), then compare.</p>
        ) : (
          <fieldset className="px-4 py-2">
            <legend className="sr-only">The core to compare with</legend>
            <ul className="divide-y">
              {list.map((c) => (
                <li key={c.id}>
                  <label className="flex cursor-pointer flex-wrap items-center gap-x-3 gap-y-0.5 py-1.5 text-xs">
                    <input type="radio" name="core-cmp" value={c.id} checked={pick === c.id} onChange={() => setPick(c.id)} />
                    <span className="font-mono text-fg">{c.name}</span>
                    <span className="text-muted">{c.node}{c.version ? ` · ${c.version}` : ''}{c.at ? ` · ${clock(c.at)}` : ''}{c.how ? ` · ${c.how}` : ''}</span>
                    {c.readers && <span className="text-muted">{c.readers.done} of {c.readers.total} readers</span>}
                    {c.verdict?.line && <span className="min-w-0 flex-1 truncate text-muted" title={c.verdict.line}>{c.verdict.line}</span>}
                  </label>
                </li>
              ))}
            </ul>
          </fieldset>
        )}
      <div className="flex gap-2 border-t px-4 py-2.5">
        <Button size="sm" onClick={() => onCompare(pick)} disabled={!pick} why="Choose a core first">Compare</Button>
        <Button size="sm" variant="ghost" onClick={onCancel}>Cancel</Button>
      </div>
    </section>
  )
}

function secs(s) {
  if (s == null) return ''
  const a = Math.abs(s)
  if (a < 10) return `${Math.round(s * 10) / 10} s`
  if (a < 600) return `${Math.round(s)} s`
  return `${Math.round(s / 6) / 10} min`
}

function Side({ side, label }) {
  if (!side) return null
  return (
    <div className="min-w-0 rounded-lg border px-3 py-2 text-xs">
      <div className="text-[11px] uppercase tracking-wide text-muted">{label}</div>
      <div className="truncate font-mono text-fg" title={side.name}>{side.name}</div>
      <div className="text-muted">
        {side.source || side.node}{side.version ? ` · ${side.version}` : ''}{side.pid ? ` · pid ${side.pid}` : ''}
        {side.at ? ` · ${clock(side.at)}` : ' · time not known'}
      </div>
    </div>
  )
}

// behindLabel: "(many behind it)" from MANY_BEHIND threads on, else the count (MySQL re-test 4:
// "many" for 2 or 3).
const MANY_BEHIND = 5
export function behindLabel(r) {
  const n = Math.max(r?.a?.behind || 0, r?.b?.behind || 0)
  return n >= MANY_BEHIND ? '(many behind it)' : n > 0 ? `(${n} behind it)` : ''
}

function RootList({ title, roots, empty, tone }) {
  return (
    <div className="min-w-0">
      <h4 className="mb-1 flex items-center gap-2 text-xs font-semibold text-fg">{title} <StatusPill tone={roots.length ? tone : 'muted'} label={String(roots.length)} /></h4>
      {roots.length === 0 ? <p className="text-[11px] text-muted">{empty}</p> : (
        <ul className="space-y-1">
          {roots.map((r) => (
            <li key={r.id} className="text-xs">
              <span className="text-fg">{r.text}</span>
              {r.significant && <span className="ml-1 text-[11px] text-danger">{behindLabel(r)}</span>}
              {r.deadlock && <span className="ml-1 text-[11px] text-danger">(deadlock)</span>}
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}

function ReaderChanges({ reader, focus }) {
  const ref = useRef(null)
  useEffect(() => { if (focus) ref.current?.focus() }, [focus])
  return (
    <section id={cmpAnchor(reader.id)} ref={ref} tabIndex={-1} aria-label={`Changes in ${reader.id}`}
      className={`ui-card rounded-xl border bg-surface outline-none ${focus ? 'ring-2 ring-primary/40' : ''}`}>
      <div className="ui-card-head flex flex-wrap items-center gap-2 border-b px-4 py-2">
        <h4 className="font-mono text-xs font-semibold text-fg">{reader.id}</h4>
        <span className="text-[11px] text-muted">{reader.changes.length} change{reader.changes.length === 1 ? '' : 's'}{reader.more ? `, ${reader.more} more not listed` : ''}</span>
      </div>
      <ul className="divide-y">
        {reader.changes.map((c, i) => {
          const [tone, word] = CHANGE_KIND[c.kind] || ['muted', c.kind]
          return (
            <li key={`${c.subject}-${c.kind}-${i}`} className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5 px-4 py-1.5 text-xs">
              <StatusPill tone={tone} label={word} className="shrink-0" />
              <span className="min-w-0 flex-1 text-fg">{c.text}</span>
              {c.section && c.section !== 'facts' && <span className="text-[11px] text-muted">{c.section}</span>}
            </li>
          )
        })}
      </ul>
    </section>
  )
}

// CompareView: the comparison. onBack returns to the core; onOpen(coreId) opens one of the two.
export function CompareView({ data, error, onBack, onOpen }) {
  const [focus, setFocus] = useState('')
  useEffect(() => { if (!focus) return undefined; const t = setTimeout(() => setFocus(''), 2500); return () => clearTimeout(t) }, [focus])
  const back = onBack && <Button size="sm" variant="ghost" onClick={onBack}>Back to the core</Button>
  if (error) {
    return (
      <div className="space-y-2">
        <p className="rounded-xl border border-danger/40 bg-danger/5 px-4 py-3 text-xs text-danger" role="alert">The cores could not be compared: {error}</p>
        {back}
      </div>
    )
  }
  if (!data) return <p className="rounded-xl border bg-surface px-4 py-3 text-xs text-muted" role="status">Comparing the two cores…</p>
  const readers = data.readers || []
  const has = new Set(readers.map((r) => r.id))
  const go = (rid) => {
    if (!has.has(rid)) return
    setFocus(rid)
    document.getElementById(cmpAnchor(rid))?.scrollIntoView?.({ block: 'start', behavior: 'smooth' })
  }
  const roots = data.roots || { persisting: [], new: [], resolved: [] }
  return (
    <div className="space-y-3">
      <section aria-labelledby="core-cmp-title" className="ui-card space-y-3 rounded-xl border bg-surface px-4 py-3">
        <div className="flex flex-wrap items-center gap-2">
          <h3 id="core-cmp-title" className="text-sm font-semibold text-fg">Two cores compared</h3>
          {data.between_s != null && <StatusPill tone="info" label={`${secs(data.between_s)} apart`} />}
          <StatusPill tone={data.sameBuild ? 'success' : 'warning'} label={data.sameBuild ? 'same build' : 'builds differ or not known'} />
          {!data.sameServer && <StatusPill tone="info" label="different servers" />}
          {data.sameServer && !data.sameProcess && <StatusPill tone="warning" label="restarted between" />}
          <span className="ml-auto flex gap-2">{back}</span>
        </div>
        <div className="grid gap-2 sm:grid-cols-2">
          <Side side={data.a} label="Earlier" />
          <Side side={data.b} label="Later" />
        </div>
        {onOpen && (
          <div className="flex flex-wrap gap-2 text-[11px]">
            <button type="button" onClick={() => onOpen(data.a.id)} className="text-primary hover:underline">Open the earlier core</button>
            <span aria-hidden="true">·</span>
            <button type="button" onClick={() => onOpen(data.b.id)} className="text-primary hover:underline">Open the later core</button>
          </div>
        )}
        <ul aria-label="What changed" className="space-y-1.5">
          {(data.summary || []).map((s, i) => (
            <li key={i} className="flex items-start gap-2 text-sm leading-relaxed">
              <StatusPill tone={LINE_TONE[s.tone] || 'muted'} label={LINE_WORD[s.tone] || 'Change'} className="mt-0.5 shrink-0" />
              {s.evidence && has.has(s.evidence) ? (
                <button type="button" onClick={() => go(s.evidence)} title={`Evidence: ${s.evidence}`}
                  className="text-left text-fg underline decoration-dotted decoration-1 underline-offset-[3px] hover:text-primary hover:decoration-solid focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary/40">
                  {s.text}
                </button>
              ) : <span className="text-fg">{s.text}</span>}
            </li>
          ))}
        </ul>
      </section>

      <section aria-label="Roots of the wait graph" className="ui-card rounded-xl border bg-surface">
        <div className="ui-card-head border-b px-4 py-2.5">
          <h3 className="text-sm font-semibold text-fg">Roots of the wait graph</h3>
          <p className="text-[11px] text-muted">The same root in both cores, with sessions still behind it, is strong evidence of a hang.</p>
        </div>
        {data.sameProcess ? (
          <div className="grid gap-4 px-4 py-3 md:grid-cols-3">
            <RootList title="Persisting" roots={roots.persisting || []} tone="danger" empty="No root is in both cores." />
            <RootList title="New" roots={roots.new || []} tone="warning" empty="No new root in the later core." />
            <RootList title="Resolved" roots={roots.resolved || []} tone="success" empty="No root of the earlier core went." />
          </div>
        ) : <p className="px-4 py-3 text-xs text-muted">Not matched: the cores are of {data.sameServer ? 'two runs of the server (it restarted)' : 'different servers'}.</p>}
      </section>

      <div className="space-y-3">
        <h3 className="text-xs font-semibold uppercase tracking-wide text-muted">By reader</h3>
        {readers.length === 0 && <p className="rounded-xl border bg-surface px-4 py-3 text-xs text-muted">Nothing differs in the readers both cores have results for.</p>}
        {readers.map((r) => <ReaderChanges key={r.id} reader={r} focus={focus === r.id} />)}
        {((data.onlyA || []).length > 0 || (data.onlyB || []).length > 0) && (
          <p className="text-[11px] text-muted">
            Not compared: {[...(data.onlyA || []).map((x) => `${x} (earlier only)`), ...(data.onlyB || []).map((x) => `${x} (later only)`)].join(', ')}.
            Run the same readers on both cores to compare them.
          </p>
        )}
      </div>
    </div>
  )
}

// CompareFlow: the picker, then the view; it owns the two requests.
export function CompareFlow({ api, coreId, engine, onBack, onOpen }) {
  const [cores, setCores] = useState(null)
  const [listErr, setListErr] = useState('')
  const [withId, setWithId] = useState('')
  const [data, setData] = useState(null)
  const [err, setErr] = useState('')
  useEffect(() => {
    let live = true
    api.cores().then((r) => { if (live) setCores(r?.cores || []) }).catch((e) => { if (live) { setCores([]); setListErr(e.message) } })
    return () => { live = false }
  }, [api])
  useEffect(() => {
    if (!withId) return undefined
    let live = true
    setData(null); setErr('')
    api.compare(coreId, withId).then((r) => { if (live) setData(r) }).catch((e) => { if (live) setErr(e.message) })
    return () => { live = false }
  }, [api, coreId, withId])
  if (!withId) return <ComparePicker cores={cores} current={coreId} engine={engine} onCompare={setWithId} onCancel={onBack} error={listErr} />
  return <CompareView data={data} error={err} onBack={onBack} onOpen={onOpen} />
}

// ---------------------------------------------------------------- members of one cluster

// isGaleraCore: a core of a Galera member, as the cores list says (its product, or a Galera
// reader having read it).
const isGaleraCore = (c) => !!(c && (c.galera || c.product === 'pxc' || c.engine === 'galera'))

// membersOf: the cores of the open core's cluster, on whichever analysis client each is (a
// member's core on a Linux Client, another's on the hidden client): the same cluster UUID once
// galera.state has read both, else a Galera core of the same stack. The open core is always in
// the list, first, even when the cores list does not have it. Exported for the smoke test.
export function membersOf(cores, current) {
  const all = cores || []
  const cur = all.find((c) => c.id === current)
  const same = (c) => {
    if (c.id === current) return true
    if (!isGaleraCore(c)) return false
    if (!cur) return true
    if (cur.cluster && c.cluster) return c.cluster === cur.cluster
    return String(c.stackId) === String(cur.stackId) || (!!cur.cluster && c.cluster === cur.cluster)
  }
  const list = all.filter(same)
  const self = cur || (current ? { id: current, name: String(current).split('~').slice(2).join('~') || current } : null)
  return self ? [self, ...list.filter((c) => c.id !== current)] : list
}

// MembersPicker: this core and the other cores of its cluster; two or more are chosen.
export function MembersPicker({ cores, current, onCompare, onCancel, error }) {
  const list = membersOf(cores, current)
  const [picked, setPicked] = useState(() => new Set(current ? [current] : []))
  const toggle = (id) => setPicked((p) => { const n = new Set(p); if (n.has(id)) n.delete(id); else n.add(id); return n })
  return (
    <section aria-labelledby="core-members-pick" className="ui-card rounded-xl border bg-surface">
      <div className="ui-card-head flex flex-wrap items-center gap-2 border-b px-4 py-2.5">
        <h3 id="core-members-pick" className="text-sm font-semibold text-fg">Compare members</h3>
        <span className="text-[11px] text-muted">one core per member of the cluster, taken close in time</span>
      </div>
      {error && <p className="px-4 py-2 text-xs text-danger" role="alert">{error}</p>}
      {cores === null ? <p className="px-4 py-3 text-xs text-muted" role="status">Listing the cores…</p> : (
        <fieldset className="px-4 py-2">
          <legend className="sr-only">The members’ cores</legend>
          <ul className="divide-y">
            {list.map((c) => (
              <li key={c.id}>
                <label className="flex cursor-pointer flex-wrap items-center gap-x-3 gap-y-0.5 py-1.5 text-xs">
                  <input type="checkbox" checked={picked.has(c.id)} onChange={() => toggle(c.id)} />
                  <span className="font-mono text-fg">{c.name}</span>
                  <span className="text-muted">{c.node}{c.at ? ` · ${clock(c.at)}` : ''}{c.id === current ? ' · this core' : ''}</span>
                </label>
              </li>
            ))}
          </ul>
        </fieldset>
      )}
      <div className="flex gap-2 border-t px-4 py-2.5">
        <Button size="sm" onClick={() => onCompare([...picked])} disabled={picked.size < 2} why="Choose two cores or more">Compare {picked.size} members</Button>
        <Button size="sm" variant="ghost" onClick={onCancel}>Cancel</Button>
      </div>
    </section>
  )
}

const show = (v) => (v == null || v === '' ? '–' : String(v))

// MembersView: the answer, the warnings, a row per field with a column per member, and each
// member's view of the others.
export function MembersView({ data, error, onBack, onOpen }) {
  const back = onBack && <Button size="sm" variant="ghost" onClick={onBack}>Back to the core</Button>
  if (error) {
    return (
      <div className="space-y-2">
        <p className="rounded-xl border border-danger/40 bg-danger/5 px-4 py-3 text-xs text-danger" role="alert">The members could not be compared: {error}</p>
        {back}
      </div>
    )
  }
  if (!data) return <p className="rounded-xl border bg-surface px-4 py-3 text-xs text-muted" role="status">Comparing the members…</p>
  const ms = data.members || []
  const rows = [
    ['Cluster UUID (grastate in memory)', (m) => m.uuid],
    ['seqno (grastate in memory)', (m) => m.seqno],
    ['seqno in grastate.dat beside the core', (m) => m.file_seqno],
    ['safe_to_bootstrap', (m) => m.safe_to_bootstrap],
    ['Last committed (commit monitor)', (m) => m.last_committed],
    ['Last applied', (m) => m.last_applied],
    ['Would rejoin at', (m) => (m.position != null ? `${m.position} (${m.position_from})` : null)],
    ['View', (m) => (m.view_status ? `${m.view_status}${m.view_conf_id != null ? `, id ${m.view_conf_id}` : ''}${m.view_size != null ? `, ${m.view_size} member${m.view_size === 1 ? '' : 's'}` : ''}` : null)],
    ['Core taken', (m) => ((m.taken || m.core?.at) ? clock(m.taken || m.core.at) : null)],
  ]
  const peerOf = (m, p) => (m.peers || []).find((x) => x.peer === p)
  return (
    <div className="space-y-3">
      <section aria-labelledby="core-members-title" className="ui-card space-y-2 rounded-xl border bg-surface px-4 py-3">
        <div className="flex flex-wrap items-center gap-2">
          <h3 id="core-members-title" className="text-sm font-semibold text-fg">{`${ms.length} members at one moment`}</h3>
          {data.spread_s != null && <StatusPill tone={data.spread_s > 120 ? 'warning' : 'info'} label={`taken within ${secs(data.spread_s)}`} />}
          <span className="ml-auto">{back}</span>
        </div>
        <p className="text-sm font-semibold text-fg" role="status">{data.answer?.text}</p>
        {(data.warnings || []).length > 0 && (
          <ul aria-label="Warnings" className="space-y-1">
            {data.warnings.map((w, i) => (
              <li key={i} className="flex items-start gap-2 text-xs"><StatusPill tone="warning" label="Note" className="mt-0.5 shrink-0" /><span className="text-fg">{w}</span></li>
            ))}
          </ul>
        )}
      </section>
      <section aria-label="Each member" className="ui-card overflow-x-auto rounded-xl border bg-surface p-4">
        <table className="w-full border-collapse text-xs" aria-label="Each member's state, side by side">
          <thead>
            <tr className="border-b text-left text-[11px] text-muted">
              <th scope="col" className="px-2 py-1.5 font-medium">Read from the core</th>
              {ms.map((m) => (
                <th key={m.core.id} scope="col" className="px-2 py-1.5 font-medium">
                  <span className="text-fg">{m.name}</span>{data.answer?.node === m.name && !data.answer?.equal ? <span className="ml-1 text-success">(bootstrap)</span> : null}
                  {onOpen && <button type="button" onClick={() => onOpen(m.core.id)} className="ml-2 font-normal text-primary hover:underline" aria-label={`Open the core of ${m.name}`}>open</button>}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {rows.map(([label, f]) => (
              <tr key={label} className="border-b last:border-0">
                <th scope="row" className="px-2 py-1.5 text-left font-normal text-muted">{label}</th>
                {ms.map((m) => <td key={m.core.id} className="px-2 py-1.5 font-mono text-fg">{show(f(m))}</td>)}
              </tr>
            ))}
          </tbody>
        </table>
      </section>
      <section aria-label="How each member saw the others" className="ui-card overflow-x-auto rounded-xl border bg-surface p-4">
        <h3 className="mb-2 text-sm font-semibold text-fg">How each member saw the others</h3>
        <table className="w-full border-collapse text-xs" aria-label="Peer state, a row per member, a column per peer">
          <thead>
            <tr className="border-b text-left text-[11px] text-muted">
              <th scope="col" className="px-2 py-1.5 font-medium">Member</th>
              {(data.peers || []).map((p) => <th key={p} scope="col" className="px-2 py-1.5 font-medium">{p}</th>)}
            </tr>
          </thead>
          <tbody>
            {ms.map((m) => (
              <tr key={m.core.id} className="border-b last:border-0">
                <th scope="row" className="px-2 py-1.5 text-left font-medium text-fg">{m.name}</th>
                {(data.peers || []).map((p) => {
                  const x = peerOf(m, p)
                  return (
                    <td key={p} className="px-2 py-1.5">
                      {!x ? <span className="text-muted">{(m.missing || []).includes('galera.gcomm') ? 'not read' : 'not known to it'}</span>
                        : x.self ? <span className="text-muted">this node</span>
                          : <span className={x.link === 'no link' ? 'text-danger' : 'text-fg'}>{x.link || 'linked'}{x.last_heard ? ` · heard ${x.last_heard}` : ''}{x.flags ? ` · ${x.flags}` : ''}</span>}
                    </td>
                  )
                })}
              </tr>
            ))}
          </tbody>
        </table>
      </section>
    </div>
  )
}

// MembersFlow: the picker, then the view.
export function MembersFlow({ api, coreId, onBack, onOpen }) {
  const [cores, setCores] = useState(null)
  const [listErr, setListErr] = useState('')
  const [chosen, setChosen] = useState(null)
  const [data, setData] = useState(null)
  const [err, setErr] = useState('')
  useEffect(() => {
    let live = true
    api.cores().then((r) => { if (live) setCores(r?.cores || []) }).catch((e) => { if (live) { setCores([]); setListErr(e.message) } })
    return () => { live = false }
  }, [api])
  useEffect(() => {
    if (!chosen) return undefined
    let live = true
    setData(null); setErr('')
    api.compareMembers(chosen).then((r) => { if (live) setData(r) }).catch((e) => { if (live) setErr(e.message) })
    return () => { live = false }
  }, [api, chosen])
  if (!chosen) return <MembersPicker cores={cores} current={coreId} onCompare={setChosen} onCancel={onBack} error={listErr} />
  return <MembersView data={data} error={err} onBack={onBack} onOpen={onOpen} />
}
