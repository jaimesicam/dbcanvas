import { StatementsHere, StatementsOf } from '../components/dbx/OpenInExplorer.jsx'
import { useEffect, useMemo, useRef, useState } from 'react'
import { Card, Button } from '../components/ui.jsx'
import { casesApi } from '../lib/casesApi.js'
import { k8sStateUpload } from '../lib/stackApi.js'
import { ShowInStates, StatesSource } from '../components/ShowInStates.jsx'
import { nudgeHandoff, sendHandoff, useHandoff } from '../lib/handoff.js'
import { useLiveRefresh } from '../lib/useRefresh.jsx'
import { useDialog } from '../components/Dialog.jsx'
import { fmtDateTime } from '../lib/time.js'

// Case Analysis — every piece of evidence about one incident on one board (cases.go).
//
// Drop anything: the page works out what each file is, which node it is about (from the
// host names, server_uuid and Galera identities inside it, not from its file name when it
// can help it) and when it was really taken. Frames hold nodes; a node a cluster's views name
// but nothing came from is drawn empty. Under the board, the coverage map: one strip per
// item on a common UTC clock, so which seconds two nodes were covered together — and
// whether the captures were taken during the incident at all — is visible at a glance.

const MEDIUM_SHORT = {
  'pt-stalk': 'pt-stalk', 'mysql-log': 'MySQL log', 'postgres-log': 'PG log', 'mongod-log': 'mongod log',
  'valkey-log': 'Valkey log', 'tool-log': 'tool log', 'pooler-log': 'pooler log', 'k8s-events': 'k8s events',
  'operator-log': 'operator log', 'slow-log': 'slow log', ftdc: 'FTDC', 'cluster-dump': 'cluster dump', 'k8s-states': 'k8s recording', 'operator-pass': 'operator debugger', 'operator-summary': 'operator summary',
  packets: 'packets', 'core-dump': 'core dump', paste: 'paste', unknown: 'no reader',
}
// The validated categorical palette (components/TimeChart.jsx), one colour per medium family.
const MEDIUM_COLOR = {
  'pt-stalk': '#2a78d6', 'mysql-log': '#1baf7a', 'postgres-log': '#1baf7a', 'mongod-log': '#1baf7a', 'valkey-log': '#1baf7a',
  'tool-log': '#eda100', 'pooler-log': '#eda100', 'k8s-events': '#4a3aa7', 'operator-log': '#4a3aa7', 'cluster-dump': '#4a3aa7', 'k8s-states': '#4a3aa7', 'operator-pass': '#4a3aa7', 'operator-summary': '#4a3aa7',
  ftdc: '#e87ba4', packets: '#eb6834', 'core-dump': '#e34948', 'slow-log': '#008300', paste: '#888', unknown: '#888',
}

export default function CaseAnalysis() {
  const [list, setList] = useState([])
  const [media, setMedia] = useState({})
  const [cur, setCur] = useState(null)
  const [busy, setBusy] = useState('')
  const [error, setError] = useState(null)
  const [note, setNote] = useState(null)
  const importRef = useRef(null)

  const reload = () => casesApi.list().then((r) => { setList(r.cases || []); setMedia(r.media || {}) }).catch((e) => setError(e.message))
  useEffect(() => { reload() }, [])
  // The list and the open case: another tab may have added evidence to it.
  useLiveRefresh(() => Promise.all([reload(), cur ? casesApi.get(cur.id).then(setCur).catch(() => {}) : null]))
  const [dialog, ask] = useDialog()

  async function act(label, fn) {
    setError(null); setBusy(label)
    try { return await fn() } catch (e) { setError(e.message) } finally { setBusy('') }
  }
  const open = (id) => act('Opening', async () => setCur(await casesApi.get(id)))
  // Another page (Query Runner's "Open in Case Analysis") hands over a case to open.
  useHandoff('case.open', (v) => { const id = Number(v); if (id) { open(id); reload() } })
  const create = () => act('Creating', async () => { const c = await casesApi.create(''); setCur(c); reload() })
  const drop = (id) => act('Deleting', async () => { await casesApi.remove(id); if (cur?.id === id) setCur(null); reload() })
  const add = (opts) => act('Reading the evidence', async () => {
    const r = await casesApi.add(cur.id, opts)
    setCur(r.case)
    setNote(r.skipped?.length ? `Not added: ${r.skipped.join('; ')}` : `${r.added?.length || 0} item(s) added.`)
    reload()
  })
  const tag = (iid, patch) => act('Saving', async () => setCur(await casesApi.tag(cur.id, iid, patch)))
  const topo = (op) => act('Saving', async () => setCur(await casesApi.topology(cur.id, op)))
  const removeItem = (iid) => act('Removing', async () => { setCur(await casesApi.removeItem(cur.id, iid)); reload() })

  return (
    <div className="space-y-4">
      <header>
        <p className="text-sm text-muted">Every piece of evidence about one incident on one board — captures, logs, dumps from every node — placed on its node and on one clock.</p>
      </header>
      {dialog}
      {error && <div className="rounded-lg border border-danger/40 bg-danger/10 px-3 py-2 text-sm text-danger">{error}</div>}
      <div className="grid gap-4 lg:grid-cols-[260px_1fr]">
        {/* The buttons sit on a row of their own under the title: beside it, in a column this
            narrow, "New investigation" wrapped and squeezed the title at some widths. */}
        <Card title="Investigations">
          <div className="-mt-1 mb-2 flex items-center gap-1.5">
          <Button size="sm" className="whitespace-nowrap lg:flex-1" onClick={create} disabled={!!busy}>New investigation</Button>
          <Button size="sm" variant="ghost" className="shrink-0" onClick={() => importRef.current?.click()} disabled={!!busy} why="Import an exported investigation (.case.tar.gz)">Import</Button>
          <input ref={importRef} type="file" accept=".gz,.tgz" className="hidden" onChange={(e) => { const f = e.target.files?.[0]; e.target.value = ''; if (f) act('Importing', async () => { const r = await casesApi.importCase(f); setCur(r.case); setNote(r.dropped?.length ? `Left out (missing or altered): ${r.dropped.join(', ')}` : 'Imported.'); reload() }) }} />
          </div>
          <ul className="-mx-2 max-h-[70vh] space-y-0.5 overflow-auto text-xs">
            {list.length === 0 && <li className="p-2 text-muted">No investigations yet.</li>}
            {list.map((c) => (
              <li key={c.id} className={`group flex items-center gap-1 rounded px-2 py-1.5 ${cur?.id === c.id ? 'bg-surface2' : 'hover:bg-surface2'}`}>
                <button type="button" className="min-w-0 flex-1 text-left" onClick={() => open(c.id)}>
                  <div className="truncate font-medium text-fg">{c.title}</div>
                  <div className="text-[11px] text-muted">{c.items} items · {c.nodes} nodes · {fmtDateTime(c.updatedAt)}</div>
                </button>
                <button type="button" title="Delete this investigation" className="invisible text-muted hover:text-danger group-hover:visible"
                  onClick={async () => { if (await ask.confirm({ title: `Delete "${c.title}"?`, body: 'The investigation and every file in it are deleted.', confirmLabel: 'Delete', danger: true })) drop(c.id) }}>×</button>
              </li>
            ))}
          </ul>
        </Card>
        <div className="min-w-0 space-y-4">
          {busy && <div className="text-xs text-muted">{busy}…</div>}
          {note && <div className="text-xs text-muted">{note}</div>}
          {cur ? <CaseView c={cur} media={media} ask={ask} onError={setError} onAdd={add} onTag={tag} onTopo={topo} onRemove={removeItem}
            onRename={(title) => act('Saving', async () => { setCur(await casesApi.update(cur.id, { title })); reload() })} />
            : <Card><div className="p-6 text-sm text-muted">Pick an investigation, or start a new one and drop evidence on it.</div></Card>}
        </div>
      </div>
    </div>
  )
}

function CaseView({ c, media, ask, onError, onAdd, onTag, onTopo, onRemove, onRename }) {
  const [drag, setDrag] = useState(false)
  const [tab, setTab] = useState('story')
  const [reading, setReading] = useState(null)
  // The reading follows the case: re-read whenever it changes (an item added, retagged…).
  useEffect(() => {
    let live = true
    setReading(null)
    if (c.items.length) casesApi.reading(c.id).then((r) => { if (live) setReading(r) }).catch((e) => onError?.(e.message))
    return () => { live = false }
  }, [c.id, c.updatedAt])
  const [win, setWin] = useState(null) // { from, to } on the coverage map
  const [hover, setHover] = useState(null)
  const fileRef = useRef(null)
  const nodeName = Object.fromEntries(c.nodes.map((n) => [n.id, n.name]))
  const tray = c.items.filter((it) => !it.nodeId)
  const dropFiles = (e, node = '') => {
    e.preventDefault(); e.stopPropagation(); setDrag(false)
    const iid = e.dataTransfer.getData('text/x-case-item')
    if (iid) { onTag(iid, { node: node || '' }); return }
    const files = [...(e.dataTransfer.files || [])]
    if (files.length) onAdd({ files, node })
  }
  return (
    <>
      <Card title={<EditableTitle value={c.title} onSave={onRename} />}
        subtitle={`${c.items.length} items · ${c.nodes.length} nodes in ${c.frames.length} frame${c.frames.length === 1 ? '' : 's'} · ${humanSize(c.size)}`}
        action={<div className="flex gap-2">
          <Button size="sm" variant="ghost" onClick={() => fileRef.current?.click()}>Add files</Button>
          <PasteButton onPaste={(text, name) => onAdd({ paste: text, name })} />
          <input ref={fileRef} type="file" multiple className="hidden" onChange={(e) => { onAdd({ files: [...e.target.files] }); e.target.value = '' }} />
        </div>}>
        <div className={`space-y-3 p-3 ${drag ? 'rounded-b-xl ring-2 ring-accent' : ''}`}
          onDragOver={(e) => { e.preventDefault(); setDrag(true) }} onDragLeave={() => setDrag(false)} onDrop={(e) => dropFiles(e)}>
          {c.items.length === 0 && (
            <div className="rounded-lg border border-dashed p-8 text-center text-sm text-muted">
              Drop pt-stalk archives, error logs, cluster dumps, FTDC, packet captures, core dumps — or an archive of them — anywhere here.
              Each is recognised and placed on the node it is about.
            </div>
          )}
          <Board c={c} onDrop={dropFiles} hover={hover} setHover={setHover} onTopo={onTopo} ask={ask} onError={onError} />
          {tray.length > 0 && (
            <div className="rounded-lg border border-dashed p-2" onDragOver={(e) => e.preventDefault()} onDrop={(e) => dropFiles(e, '')}>
              <div className="mb-1 text-[11px] font-semibold text-muted">Tray — nothing in these names a node; drag each onto one</div>
              <div className="flex flex-wrap gap-1.5">{tray.map((it) => <Chip key={it.id} it={it} c={c} hover={hover} setHover={setHover} onError={onError} />)}</div>
            </div>
          )}
        </div>
      </Card>
      <Coverage c={c} win={win} setWin={setWin} hover={hover} setHover={setHover} />
      <Card title="Reading" subtitle="Every reader's findings on the investigation's nodes and clock, joined across media. Predictions are not made yet.">
        <div className="flex gap-1 border-b px-3">
          {[['story', 'Story'], ['questions', 'Questions'], ['gaps', 'Gaps'], ['evidence', 'Evidence'], ['clocks', 'Clocks and anchors'], ['media', 'What each medium sees'], ['report', 'Report']].map(([id, label]) => (
            <button key={id} type="button" onClick={() => setTab(id)}
              className={`-mb-px border-b-2 px-3 py-2 text-xs ${tab === id ? 'border-accent text-fg' : 'border-transparent text-muted hover:text-fg'}`}>{label}</button>
          ))}
        </div>
        <div className="p-3">
          {tab === 'story' && <Story c={c} r={reading} win={win} onError={onError} />}
          {tab === 'questions' && <Questions r={reading} />}
          {tab === 'gaps' && <Gaps c={c} r={reading} />}
          {tab === 'report' && <Report c={c} />}
          {tab === 'evidence' && <EvidenceTable c={c} nodeName={nodeName} onTag={onTag} onRemove={onRemove} win={win} ask={ask} onError={onError} />}
          {tab === 'clocks' && <Clocks c={c} onTag={onTag} />}
          {tab === 'media' && <MediaTable c={c} media={media} />}
        </div>
      </Card>
    </>
  )
}

const LEVEL_CLS = { crit: 'border-danger/50 bg-danger/5', warn: 'border-warning/50 bg-warning/5', info: 'border-border', ok: 'border-border' }
const LEVEL_WORD = { crit: 'critical', warn: 'warning', info: 'note', ok: 'ok' }

// Evidence whose text can hold statements. The archives are read by their own pages.
const STATEMENT_MEDIA = new Set(['slow-log', 'paste', 'unknown', 'mysql-log', 'postgres-log', 'mongod-log'])
const MEDIUM_ENGINE = { 'pt-stalk': 'mysql', 'mysql-log': 'mysql', 'slow-log': 'mysql', 'postgres-log': 'postgres', 'mongod-log': 'mongodb', 'valkey-log': 'valkey' }

// evidenceSource is where a statement of an item is from. An investigation holds files, so it names
// a server and not which running one: the Explorer asks, with the ones of that name first.
export const evidenceSource = (c, it) => ({
  from: 'Investigations', name: (c.nodes || []).find((n) => n.id === it?.nodeId)?.name || '', engine: MEDIUM_ENGINE[it?.medium] || it?.facts?.engine || '', title: it?.name || '',
})

// Story: incidents in time order, each reading with its source badges and citations; a
// reading another medium explains says so; joined readings (two media agreeing, or
// contradicting) are drawn with both badges.
function Story({ c, r, win, onError }) {
  const [open, setOpen] = useState(null)
  const [showEvents, setShowEvents] = useState(false)
  if (!c.items.length) return <div className="text-xs text-muted">Add evidence to read.</div>
  if (!r) return <div className="text-xs text-muted">Reading…</div>
  const nodeName = Object.fromEntries(c.nodes.map((n) => [n.id, n.name]))
  const itemName = Object.fromEntries(c.items.map((it) => [it.id, it]))
  const byID = Object.fromEntries(r.readings.map((x) => [x.id, x]))
  const inWin = (x) => !win || (x.at >= win.from && x.at <= win.to)
  const joins = r.readings.filter((x) => x.kind === 'joined' && inWin(x))
  const events = r.readings.filter((x) => x.kind === 'event' && inWin(x))
  const reading = (x) => (
    <li key={x.id} className={`rounded border-l-2 px-2 py-1.5 ${LEVEL_CLS[x.level] || ''}`}>
      <div className="flex flex-wrap items-baseline gap-x-2 text-[11px]">
        <span className="font-mono text-muted">{x.at ? fmtUTC(x.at) : '—'}</span>
        <span className="font-semibold text-fg">{x.title}</span>
        <span className="text-muted">{(x.nodes || []).map((n) => nodeName[n] || n).join(', ')}</span>
        {(x.media || []).map((m) => <span key={m} className="rounded px-1 text-[10px] text-white" style={{ background: MEDIUM_COLOR[m] || '#888' }}>{MEDIUM_SHORT[m] || m}</span>)}
        <span className="text-muted">{LEVEL_WORD[x.level]}{x.confidence ? ' · ' + x.confidence : ''}</span>
        {x.cites?.length > 0 && <button type="button" className="ml-auto text-muted underline decoration-dotted" onClick={() => setOpen(open === x.id ? null : x.id)}>{open === x.id ? 'hide' : 'evidence'} ({x.cites.length})</button>}
      </div>
      <div className="text-xs text-fg">{x.text}</div>
      {x.explainedBy && byID[x.explainedBy] && <div className="text-[11px] text-muted">Explained by {byID[x.explainedBy].title} at {fmtUTC(byID[x.explainedBy].at)} ({(byID[x.explainedBy].media || []).map((m) => MEDIUM_SHORT[m] || m).join(', ')}).</div>}
      {x.advice && <div className="text-[11px] text-muted">What to do: {x.advice}</div>}
      {open === x.id && (
        <div className="mt-1 space-y-1">
          {x.cites.map((ct, i) => (
            <div key={i} className="rounded border p-1.5 text-[11px]">
              <div className="mb-0.5 flex flex-wrap gap-x-2 text-muted">
                <button type="button" className="font-mono text-fg underline decoration-dotted" onClick={() => itemName[ct.item] && openInReader(c, itemName[ct.item], onError)}>{itemName[ct.item]?.name || ct.item}</button>
                {ct.file && ct.file !== itemName[ct.item]?.name && <span className="font-mono">{ct.file}</span>}
                {ct.t ? <span>{fmtUTC(ct.t)}</span> : null}
                {ct.line ? <span>line {ct.line}</span> : null}
                {ct.sample ? <span>sample {ct.sample}</span> : null}
                {ct.what && <span>{ct.what}</span>}
              </div>
              {ct.excerpt && <pre className="max-h-40 overflow-auto whitespace-pre-wrap font-mono text-[11px] text-fg">{ct.excerpt}</pre>}
              {ct.excerpt && <StatementsHere {...evidenceSource(c, itemName[ct.item])} text={ct.excerpt} />}
            </div>
          ))}
        </div>
      )}
    </li>
  )
  return (
    <div className="space-y-4 text-xs">
      {r.incidents.length === 0 && <div className="text-muted">Nothing in the evidence rises to a warning{win ? ' in this window' : ''}.</div>}
      {r.incidents.filter((in_) => !win || (in_.to >= win.from && in_.from <= win.to)).map((in_) => (
        <div key={in_.n}>
          <div className="mb-1 flex flex-wrap items-baseline gap-x-2">
            <span className="text-sm font-semibold text-fg">Incident {in_.n} — {in_.title}</span>
            <span className="text-muted">{fmtUTC(in_.from)} → {fmtUTC(in_.to)} UTC · {in_.nodes.map((n) => nodeName[n] || n).join(', ')}</span>
          </div>
          <ul className="space-y-1">{in_.readings.map((id) => byID[id]).filter(Boolean).filter(inWin).map(reading)}</ul>
        </div>
      ))}
      {joins.length > 0 && (
        <div>
          <div className="mb-1 text-sm font-semibold text-fg">Across items and media</div>
          <ul className="space-y-1">{joins.map(reading)}</ul>
        </div>
      )}
      {events.length > 0 && (
        <div>
          <button type="button" className="mb-1 text-sm font-semibold text-fg underline decoration-dotted" onClick={() => setShowEvents(!showEvents)}>
            {showEvents ? 'Hide' : 'Show'} the {events.length} events read from the captures' counters
          </button>
          <div className="text-[11px] text-muted">Statements such as ALTER and FLUSH, state changes, large transactions: what was done to each server, with its second. One that explains a finding is listed under its incident.</div>
          {showEvents && <ul className="mt-1 space-y-1">{events.map(reading)}</ul>}
        </div>
      )}
      {r.notRead?.length > 0 && <div className="text-[11px] text-muted">{r.notRead.map((s, i) => <div key={i}>{s}</div>)}</div>}
    </div>
  )
}

function Questions({ r }) {
  if (!r) return <div className="text-xs text-muted">Reading…</div>
  const cls = { answered: 'text-success', partly: 'text-warning', blind: 'text-danger' }
  return (
    <table className="w-full text-xs">
      <thead className="text-left text-muted"><tr><th className="py-1 pr-2">Question</th><th className="pr-2">Status</th><th className="pr-2">Answer</th><th>Why, and what answers it</th></tr></thead>
      <tbody>
        {r.questions.map((q) => (
          <tr key={q.id} className="border-t align-top">
            <td className="py-1.5 pr-2 font-medium text-fg">{q.text}</td>
            <td className={`pr-2 ${cls[q.status] || ''}`}>{q.status}</td>
            <td className="pr-2">{q.answer || '—'}{q.by?.length ? ` (${q.by.length})` : ''}</td>
            <td className="text-muted">{q.why}. <span className="text-[11px]">Answered by: {q.media}.</span></td>
          </tr>
        ))}
      </tbody>
    </table>
  )
}

function Gaps({ c, r }) {
  if (!r) return <div className="text-xs text-muted">Reading…</div>
  if (!r.gaps.length) return <div className="text-xs text-muted">Nothing obvious is missing.</div>
  return (
    <ol className="list-decimal space-y-2 pl-5 text-xs">
      {r.gaps.map((g, i) => (
        <li key={i}>
          <div className="text-fg">{g.text}</div>
          {g.collect && <div className="text-[11px] text-muted">Collect: <span className="font-mono">{g.collect}</span></div>}
        </li>
      ))}
    </ol>
  )
}

function Report({ c }) {
  const [redact, setRedact] = useState(true)
  return (
    <div className="space-y-2 text-xs">
      <p className="text-muted">The investigation as a document: summary, coverage, what happened with its sources, what was ruled out, what is not covered, what to collect next and what to do. Redaction replaces host names, file names, addresses, UUIDs and quoted literals with tokens, one mapping for the whole report.</p>
      <label className="flex items-center gap-1.5"><input type="checkbox" checked={redact} onChange={(e) => setRedact(e.target.checked)} /> Redact</label>
      <div className="flex gap-2">
        <a className="rounded border px-2 py-1 hover:bg-surface2" href={casesApi.reportUrl(c.id, 'md', redact)}>Download Markdown</a>
        <a className="rounded border px-2 py-1 hover:bg-surface2" href={casesApi.reportUrl(c.id, 'html', redact)}>Download HTML</a>
      </div>
      <p className="pt-2 text-muted">To move the investigation itself — its items, tags, clocks and notes — to another installation, export it as one archive (not redacted) and import it there.</p>
      <a className="inline-block rounded border px-2 py-1 hover:bg-surface2" href={casesApi.exportUrl(c.id)}>Export the investigation</a>
    </div>
  )
}

function EditableTitle({ value, onSave }) {
  const [edit, setEdit] = useState(false)
  const [v, setV] = useState(value)
  useEffect(() => setV(value), [value])
  if (!edit) return <button type="button" className="text-left hover:underline" title="Rename" onClick={() => setEdit(true)}>{value}</button>
  return (
    <form onSubmit={(e) => { e.preventDefault(); setEdit(false); if (v.trim() && v !== value) onSave(v.trim()) }}>
      <input autoFocus value={v} onChange={(e) => setV(e.target.value)} onBlur={() => setEdit(false)}
        className="w-72 rounded border bg-surface px-1.5 py-0.5 text-sm" />
    </form>
  )
}

function PasteButton({ onPaste }) {
  const [open, setOpen] = useState(false)
  const [text, setText] = useState('')
  const [name, setName] = useState('')
  return (
    <>
      <Button size="sm" variant="ghost" onClick={() => setOpen(!open)}>Paste</Button>
      {open && (
        <div className="absolute right-4 z-20 mt-9 w-[420px] rounded-lg border bg-surface p-3 shadow-lg">
          <input value={name} onChange={(e) => setName(e.target.value)} placeholder="name (optional)" className="mb-2 w-full rounded border bg-surface px-2 py-1 text-xs" />
          <textarea value={text} onChange={(e) => setText(e.target.value)} rows={8} placeholder="SHOW ENGINE INNODB STATUS, SHOW REPLICA STATUS, a log excerpt…"
            className="w-full rounded border bg-surface p-2 font-mono text-[11px]" />
          <div className="mt-2 flex justify-end gap-2">
            <Button size="sm" variant="ghost" onClick={() => setOpen(false)}>Cancel</Button>
            <Button size="sm" disabled={!text.trim()} onClick={() => { onPaste(text, name); setText(''); setName(''); setOpen(false) }}>Add</Button>
          </div>
        </div>
      )}
    </>
  )
}

// Board: frames with their nodes; each node a drop target with its items as chips.
function Board({ c, onDrop, hover, setHover, onTopo, ask, onError }) {
  const [over, setOver] = useState('')
  if (c.nodes.length === 0) return null
  return (
    <div className="flex flex-wrap gap-3">
      {c.frames.map((fr) => {
        const nodes = c.nodes.filter((n) => n.frameId === fr.id)
        return (
          <div key={fr.id} className="min-w-[220px] flex-1 rounded-lg border bg-surface2/40 p-2">
            <div className="mb-1.5 flex items-baseline gap-2 text-[11px]">
              <span className="font-semibold text-fg">{fr.name}</span>
              <span className="text-muted">{fr.kind}</span>
            </div>
            <div className="flex flex-wrap gap-2">
              {nodes.map((n) => {
                const items = c.items.filter((it) => it.nodeId === n.id)
                const empty = items.length === 0
                return (
                  <div key={n.id} title={n.why || ''}
                    onDragOver={(e) => { e.preventDefault(); setOver(n.id) }} onDragLeave={() => setOver('')}
                    onDrop={(e) => { setOver(''); onDrop(e, n.id) }}
                    className={`min-w-[150px] flex-1 rounded-md border p-2 ${empty ? 'border-dashed' : 'bg-surface'} ${over === n.id ? 'ring-2 ring-accent' : ''}`}>
                    <div className="mb-1 flex items-center gap-1 text-xs">
                      <span className="font-semibold text-fg">{n.name}</span>
                      {n.aliases?.length > 0 && <span className="text-[10px] text-muted">({n.aliases.join(', ')})</span>}
                      <NodeMenu n={n} c={c} onTopo={onTopo} ask={ask} />
                    </div>
                    {empty
                      ? <div className="text-[11px] text-muted">{n.why || 'Nothing from this node yet.'} Drop its files here.</div>
                      : <div className="flex flex-wrap gap-1">{items.map((it) => <Chip key={it.id} it={it} c={c} hover={hover} setHover={setHover} onError={onError} />)}</div>}
                  </div>
                )
              })}
            </div>
          </div>
        )
      })}
    </div>
  )
}

function NodeMenu({ n, c, onTopo, ask }) {
  const [open, setOpen] = useState(false)
  const others = c.nodes.filter((x) => x.id !== n.id)
  return (
    <span className="relative ml-auto">
      <button type="button" className="px-1 text-muted hover:text-fg" onClick={() => setOpen(!open)} aria-label={`Change ${n.name}`}>⋯</button>
      {open && (
        <div className="absolute right-0 z-20 mt-1 w-56 rounded-md border bg-surface p-1 text-[11px] shadow-lg" onMouseLeave={() => setOpen(false)}>
          <button type="button" className="block w-full rounded px-2 py-1 text-left hover:bg-surface2"
            onClick={async () => { setOpen(false); const name = await ask.prompt({ title: 'Rename ' + n.name, label: 'Name', defaultValue: n.name }); if (name) onTopo({ op: 'rename-node', node: n.id, name }) }}>Rename</button>
          {others.length > 0 && <div className="px-2 pt-1 text-muted">Same server as…</div>}
          {others.map((o) => (
            <button key={o.id} type="button" className="block w-full rounded px-2 py-1 text-left hover:bg-surface2"
              onClick={() => { setOpen(false); onTopo({ op: 'merge-nodes', node: n.id, into: o.id }) }}>{o.name}</button>
          ))}
          <button type="button" className="mt-1 block w-full rounded px-2 py-1 text-left text-danger hover:bg-surface2"
            onClick={() => { setOpen(false); onTopo({ op: 'remove-node', node: n.id }) }}>Remove (its items go to the tray)</button>
        </div>
      )}
    </span>
  )
}

// Chip: one item. Drag it to another node; click to open it in its reader.
function Chip({ it, c, hover, setHover, onError }) {
  const lit = hover === it.id
  return (
    <button type="button" draggable onDragStart={(e) => e.dataTransfer.setData('text/x-case-item', it.id)}
      onMouseEnter={() => setHover(it.id)} onMouseLeave={() => setHover(null)}
      onClick={() => openInReader(c, it, onError)}
      title={`${it.name}${it.why ? ' — ' + it.why : ''}${it.conflict ? ' — ' + it.conflict : ''}`}
      className={`flex items-center gap-1 rounded border px-1.5 py-0.5 text-[11px] ${lit ? 'bg-surface2' : 'bg-surface'} ${it.excluded ? 'opacity-50 line-through' : ''} ${it.conflict ? 'border-warning' : ''}`}>
      <span className="inline-block h-2 w-2 rounded-full" style={{ background: MEDIUM_COLOR[it.medium] || '#888' }} />
      <span className="max-w-[140px] truncate">{it.name}</span>
      <span className="text-muted">{MEDIUM_SHORT[it.medium] || it.medium}</span>
      {!it.clock?.fixed && it.window?.from ? <span className="text-warning" title="Clock not fixed: joins nothing until it is">⏱</span> : null}
    </button>
  )
}

async function openInReader(c, it, onError) {
  if (['k8s', 'operator', 'opsummary'].includes(it.link?.kind) && it.link.href) {
    // sent from Kubernetes States: back to that recording, moment and object (k8sevidence.go); from
    // the Operator Debugger: back to that pass, stop or snapshot (opdkeepcase.go); from Operator Summary: back to that capture,
    // problem or moment (opsevidence.go)
    location.hash = it.link.href.replace(/^#/, '')
    return
  }
  if (it.link?.kind === 'core' && it.link.core) {
    // sent from the Core dump page: back to that core's view, and to the reader, section or wait
    // root the item holds (coreinvestigation.go; CoreViews.jsx linkTarget)
    sendHandoff('dbcanvas.openCoreAt', JSON.stringify(it.link))
    location.hash = 'diagnose/core-dump'
    nudgeHandoff()
    return
  }
  if (it.medium === 'pt-stalk') {
    sendHandoff('vs.case', JSON.stringify({ caseId: c.id, itemId: it.id, name: it.name }))
    location.hash = 'stalk-summary'
    return
  }
  if (['mysql-log', 'postgres-log', 'mongod-log', 'valkey-log', 'tool-log', 'pooler-log', 'k8s-events', 'operator-log'].includes(it.medium)) {
    try {
      const b = await casesApi.logs(c.id, [it.id])
      sendHandoff('ls.bundle', b.id)
      location.hash = 'log-summary'
    } catch (e) { onError?.(e.message) }
    return
  }
  location.href = casesApi.rawUrl(c.id, it.id)
}

// Coverage: nodes down the side grouped by frame, UTC across; one strip per item; anchors as
// ticks; the seconds two or more nodes were covered together shaded on top. Drag to zoom.
function Coverage({ c, win, setWin, hover, setHover }) {
  const wrap = useRef(null)
  const [w, setW] = useState(800)
  const [sel, setSel] = useState(null)
  useEffect(() => {
    if (!wrap.current) return
    const ro = new ResizeObserver((es) => { for (const e of es) setW(Math.max(320, Math.floor(e.contentRect.width))) })
    ro.observe(wrap.current)
    return () => ro.disconnect()
  }, [])
  const items = c.items.filter((it) => it.window?.from && !it.excluded)
  const rows = useMemo(() => {
    const out = []
    for (const fr of c.frames) {
      out.push({ frame: fr })
      for (const n of c.nodes.filter((x) => x.frameId === fr.id)) out.push({ node: n })
    }
    if (c.items.some((it) => !it.nodeId && it.window?.from)) out.push({ node: { id: '', name: 'tray' } })
    return out
  }, [c])
  if (items.length === 0) {
    return <Card title="Coverage" subtitle="What each item covers in time, on one clock"><div className="p-4 text-xs text-muted">No item has a time window yet.</div></Card>
  }
  let lo = Math.min(...items.map((i) => i.window.from)), hi = Math.max(...items.map((i) => i.window.to || i.window.from))
  if (win) { lo = win.from; hi = win.to }
  if (hi <= lo) hi = lo + 60
  const pad = 110, rowH = 18, H = rows.length * rowH + 40
  const x = (t) => pad + ((t - lo) / (hi - lo)) * (w - pad - 10)
  const tAt = (px) => lo + ((px - pad) / (w - pad - 10)) * (hi - lo)
  // Seconds covered by two or more nodes at once.
  const both = overlaps(items.filter((i) => i.nodeId))
  const ticks = 5
  return (
    <Card title="Coverage" subtitle="Each item's window on one UTC clock (offsets applied). Shaded: seconds two or more nodes were covered together. Drag to zoom."
      action={win && <Button size="sm" variant="ghost" onClick={() => setWin(null)}>Whole investigation</Button>}>
      <div ref={wrap} className="p-3">
        <svg width={w} height={H} className="select-none"
          onMouseDown={(e) => { const r = e.currentTarget.getBoundingClientRect(); setSel({ a: e.clientX - r.left, b: e.clientX - r.left }) }}
          onMouseMove={(e) => { if (!sel) return; const r = e.currentTarget.getBoundingClientRect(); setSel({ ...sel, b: e.clientX - r.left }) }}
          onMouseUp={() => { if (sel && Math.abs(sel.b - sel.a) > 6) { const a = tAt(Math.min(sel.a, sel.b)), b = tAt(Math.max(sel.a, sel.b)); setWin({ from: Math.floor(a), to: Math.ceil(b) }) } setSel(null) }}
          onMouseLeave={() => setSel(null)}>
          {both.map(([a, b], i) => (
            <rect key={'o' + i} x={x(Math.max(a, lo))} y={0} width={Math.max(1, x(Math.min(b, hi)) - x(Math.max(a, lo)))} height={H - 22} fill="var(--color-fg)" opacity="0.06" />
          ))}
          {rows.map((r, i) => (
            <g key={i} transform={`translate(0, ${i * rowH})`}>
              {r.frame
                ? <text x={4} y={13} className="fill-muted" style={{ fontSize: 10, fontWeight: 600 }}>{r.frame.name}</text>
                : <text x={14} y={13} className="fill-fg" style={{ fontSize: 11 }}>{r.node.name}</text>}
              {r.node && items.filter((it) => (it.nodeId || '') === r.node.id).map((it) => {
                const a = Math.max(it.window.from, lo), b = Math.min(it.window.to || it.window.from, hi)
                if (b < lo || a > hi) return null
                return (
                  <rect key={it.id} x={x(a)} y={4} width={Math.max(3, x(b) - x(a))} height={rowH - 8} rx={2}
                    fill={MEDIUM_COLOR[it.medium] || '#888'} opacity={hover && hover !== it.id ? 0.35 : it.clock?.fixed ? 0.9 : 0.45}
                    stroke={it.clock?.fixed ? 'none' : 'var(--color-warning)'} strokeDasharray="2 2"
                    onMouseEnter={() => setHover(it.id)} onMouseLeave={() => setHover(null)}>
                    <title>{`${it.name} · ${MEDIUM_SHORT[it.medium] || it.medium}\n${fmtUTC(it.window.from)} – ${fmtUTC(it.window.to)} UTC${it.clock?.fixed ? '' : '\nclock not fixed'}`}</title>
                  </rect>
                )
              })}
            </g>
          ))}
          {(c.anchors || []).map((an, i) => {
            const it = c.items.find((x) => x.id === an.b)
            if (!it?.window?.from) return null
            return <line key={'a' + i} x1={x(it.window.from)} x2={x(it.window.from)} y1={0} y2={H - 22} stroke={an.conflict ? 'var(--color-danger)' : 'var(--color-warning)'} strokeDasharray="3 3"><title>{an.note}</title></line>
          })}
          {Array.from({ length: ticks }, (_, i) => lo + ((hi - lo) * i) / (ticks - 1)).map((t, i) => (
            <text key={'t' + i} x={x(t)} y={H - 6} textAnchor={i === 0 ? 'start' : i === ticks - 1 ? 'end' : 'middle'} className="fill-muted" style={{ fontSize: 10 }}>{fmtUTC(t, hi - lo < 172800)}</text>
          ))}
          {sel && <rect x={Math.min(sel.a, sel.b)} y={0} width={Math.abs(sel.b - sel.a)} height={H - 22} fill="var(--color-accent, #2a78d6)" opacity="0.15" />}
        </svg>
        {win && <div className="mt-1 text-[11px] text-muted">Window {fmtUTC(win.from)} – {fmtUTC(win.to)} UTC · {items.filter((it) => it.window.to >= win.from && it.window.from <= win.to).length} items cover it</div>}
      </div>
    </Card>
  )
}

// overlaps: the time ranges in which items on two or more different nodes are covering.
function overlaps(items) {
  const ev = []
  for (const it of items) { ev.push([it.window.from, 1, it.nodeId]); ev.push([it.window.to || it.window.from, -1, it.nodeId]) }
  ev.sort((a, b) => a[0] - b[0] || b[1] - a[1])
  const live = new Map()
  const out = []
  let start = null
  for (const [t, d, n] of ev) {
    live.set(n, (live.get(n) || 0) + d)
    if (live.get(n) <= 0) live.delete(n)
    if (live.size >= 2 && start === null) start = t
    if (live.size < 2 && start !== null) { if (t > start) out.push([start, t]); start = null }
  }
  return out
}

// DumpLinks opens a cluster dump kept here in Kubernetes States, which reads it as an uploaded one.
function DumpLinks({ c, it }) {
  const find = async () => {
    const r = await k8sStateUpload(new File([await casesApi.blob(c.id, it.id)], it.name))
    return `upload:${r.upload}`
  }
  return <StatesSource value={{ find }}><ShowInStates label="Open in Kubernetes States" className="block text-left !text-[10px] font-normal" /></StatesSource>
}

function EvidenceTable({ c, nodeName, onTag, onRemove, win, ask, onError }) {
  const items = win ? c.items.filter((it) => !it.window?.from || (it.window.to >= win.from && it.window.from <= win.to)) : c.items
  return (
    <div className="overflow-x-auto">
      <table className="w-full text-xs">
        <thead className="text-left text-muted">
          <tr><th className="py-1 pr-2">Item</th><th className="pr-2">Medium</th><th className="pr-2">Node</th><th className="pr-2">Covers (UTC)</th><th className="pr-2">Tags</th><th /></tr>
        </thead>
        <tbody>
          {items.map((it) => (
            <tr key={it.id} className={`border-t align-top ${it.excluded ? 'opacity-50' : ''}`}>
              <td className="max-w-[260px] py-1.5 pr-2">
                <button type="button" className="truncate text-left font-medium text-fg hover:underline" onClick={() => openInReader(c, it, onError)}>{it.name}</button>
                {it.from && <div className="text-[10px] text-muted">from {it.from}</div>}
                {it.link?.kind === 'core' && (
                  <button type="button" className="block text-left text-[10px] text-primary hover:underline" onClick={() => openInReader(c, it, onError)}>
                    Open the core: {it.link.label || it.link.core}
                  </button>
                )}
                {it.link?.kind === 'k8s' && it.link.href && (
                  <button type="button" className="block text-left text-[10px] text-primary hover:underline" onClick={() => openInReader(c, it, onError)}>
                    Open in Kubernetes States: {it.link.label}
                  </button>
                )}
                {it.link?.kind === 'operator' && it.link.href && (
                  <button type="button" className="block text-left text-[10px] text-primary hover:underline" onClick={() => openInReader(c, it, onError)}>
                    Open in Operator debugger: {it.link.label}
                  </button>
                )}
                {it.link?.kind === 'opsummary' && it.link.href && (
                  <button type="button" className="block text-left text-[10px] text-primary hover:underline" onClick={() => openInReader(c, it, onError)}>
                    Open in Operator Summary: {it.link.label}
                  </button>
                )}
                {it.medium === 'cluster-dump' && <DumpLinks c={c} it={it} />}
                {STATEMENT_MEDIA.has(it.medium) && <StatementsOf {...evidenceSource(c, it)} size={it.size} fetchText={() => casesApi.text(c.id, it.id)} />}
                {it.facts?.summary && <div className="text-[10px] text-muted">{it.facts.summary}</div>}
                {(it.facts?.notes || []).map((n, i) => <div key={i} className="text-[10px] text-muted">{n}</div>)}
                {it.why && <div className="text-[10px] text-muted">{it.why}</div>}
                {it.conflict && <div className="text-[10px] text-warning">{it.conflict}</div>}
                {(it.facts?.problems || []).map((p, i) => <div key={i} className="text-[10px] text-danger">{p}</div>)}
              </td>
              <td className="pr-2">{MEDIUM_SHORT[it.medium] || it.medium}</td>
              <td className="pr-2">
                <select value={it.nodeId || ''} onChange={(e) => onTag(it.id, { node: e.target.value })} className="rounded border bg-surface px-1 py-0.5">
                  <option value="">tray</option>
                  {c.nodes.map((n) => <option key={n.id} value={n.id}>{n.name}</option>)}
                </select>
                {it.manual && <button type="button" className="ml-1 text-[10px] text-muted underline" onClick={() => onTag(it.id, { node: 'auto' })}>proposal</button>}
              </td>
              <td className="whitespace-nowrap pr-2">
                {it.window?.from ? <>{fmtUTC(it.window.from)}<br />{fmtUTC(it.window.to)}</> : <span className="text-muted">—</span>}
                {it.window?.from && !it.clock?.fixed ? <div className="text-[10px] text-warning">clock not fixed</div> : null}
              </td>
              <td className="pr-2"><TagEdit tags={it.tags || []} onSave={(tags) => onTag(it.id, { tags })} /></td>
              <td className="whitespace-nowrap text-right">
                <button type="button" className="text-[11px] text-muted underline" onClick={() => onTag(it.id, { excluded: !it.excluded })}>{it.excluded ? 'include' : 'exclude'}</button>
                <button type="button" className="ml-2 text-[11px] text-danger underline" onClick={async () => { if (await ask.confirm({ title: `Remove ${it.name}?`, body: 'The item and its file leave the investigation.', confirmLabel: 'Remove', danger: true })) onRemove(it.id) }}>remove</button>
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

function TagEdit({ tags, onSave }) {
  const [v, setV] = useState(tags.join(', '))
  useEffect(() => setV(tags.join(', ')), [tags.join(',')])
  return <input value={v} onChange={(e) => setV(e.target.value)} placeholder="before the change, …"
    onBlur={() => { const t = v.split(',').map((s) => s.trim()).filter(Boolean); if (t.join(',') !== tags.join(',')) onSave(t) }}
    className="w-40 rounded border bg-surface px-1 py-0.5 text-[11px]" />
}

function Clocks({ c, onTag }) {
  return (
    <div className="space-y-3 text-xs">
      <table className="w-full">
        <thead className="text-left text-muted"><tr><th className="py-1 pr-2">Item</th><th className="pr-2">Its zone</th><th className="pr-2">Offset to UTC</th><th>How</th></tr></thead>
        <tbody>
          {c.items.filter((it) => it.facts?.ownFrom).map((it) => (
            <tr key={it.id} className="border-t">
              <td className="py-1 pr-2">{it.name}</td>
              <td className="pr-2">{it.clock?.zone || <span className="text-muted">none stated</span>}</td>
              <td className="pr-2"><OffsetEdit it={it} onTag={onTag} /></td>
              <td className={it.clock?.fixed ? 'text-muted' : 'text-warning'}>{it.clock?.fixed ? it.clock.how : 'not fixed — joins nothing until it is: add that node\'s error log, or set it by hand'}</td>
            </tr>
          ))}
        </tbody>
      </table>
      <div>
        <div className="mb-1 font-semibold text-fg">Anchors</div>
        {(c.anchors || []).length === 0
          ? <div className="text-muted">None yet. A capture and the same node's error log anchor each other by the server start; a capture that sampled a restart does it by itself.</div>
          : <ul className="space-y-1">{c.anchors.map((a, i) => <li key={i} className={a.conflict ? 'text-danger' : ''}>{a.kind}: {a.note} · {a.offset >= 0 ? '+' : ''}{a.offset} s</li>)}</ul>}
      </div>
    </div>
  )
}

function OffsetEdit({ it, onTag }) {
  const [v, setV] = useState(String(it.clock?.offset || 0))
  useEffect(() => setV(String(it.clock?.offset || 0)), [it.clock?.offset])
  return (
    <span className="whitespace-nowrap">
      <input value={v} onChange={(e) => setV(e.target.value)} className="w-20 rounded border bg-surface px-1 py-0.5 font-mono text-[11px]"
        onBlur={() => { const n = parseInt(v, 10); if (!Number.isNaN(n) && n !== (it.clock?.offset || 0)) onTag(it.id, { offset: n }) }} /> s
      {it.clock?.manual && <button type="button" className="ml-1 text-[10px] text-muted underline" onClick={() => onTag(it.id, { autoClock: true })}>auto</button>}
    </span>
  )
}

function MediaTable({ c, media }) {
  const present = new Set(c.items.map((it) => it.medium))
  return (
    <table className="w-full text-xs">
      <thead className="text-left text-muted"><tr><th className="py-1 pr-2">Medium</th><th className="pr-2">Sees</th><th>Does not see</th></tr></thead>
      <tbody>
        {Object.entries(media).filter(([k]) => present.has(k)).map(([k, m]) => (
          <tr key={k} className="border-t align-top"><td className="py-1 pr-2 font-medium">{m.Label}</td><td className="pr-2">{m.Sees}</td><td className="text-muted">{m.Blind}</td></tr>
        ))}
      </tbody>
    </table>
  )
}

function fmtUTC(t, short = false) {
  if (!t) return ''
  const s = new Date(t * 1000).toISOString()
  return short ? s.slice(5, 19).replace('T', ' ') : s.slice(0, 19).replace('T', ' ')
}

function humanSize(b) {
  if (!b) return '0 B'
  if (b < 1024) return b + ' B'
  if (b < 1 << 20) return (b / 1024).toFixed(0) + ' KB'
  return (b / 1048576).toFixed(1) + ' MB'
}
