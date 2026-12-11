// LogSummaryPromote.jsx — add an upload to the lab.
//
// Shown once a note says what was actually done. Every source is fetched and run through the
// Redactor here, in the page, together with the notes and the file names, so one original gets
// one replacement everywhere; the reader sees the counts and the mapping before anything is
// sent. Only the redacted text leaves the page. The server decides what the case must find,
// from the incidents the notes are pinned to.

import { useState } from 'react'
import { Icon } from '../components/Icons.jsx'
import { Button } from '../components/ui.jsx'
import { RedactView } from '../components/scratch/RedactCard.jsx'
import { redact, DEFAULT_OPTIONS } from '../lib/scratch/redact.js'
import { logApi } from '../lib/logApi.js'

// The kinds the lab counts (logsummary_promote.go lsPromoteKinds).
const KINDS = ['kill', 'stop', 'restart', 'freeze', 'partition', 'oom', 'disk-full', 'crash', 'switchover', 'failover',
  'backup', 'restore', 'ddl', 'lag', 'lock-pileup', 'connection-storm', 'dupkey', 'stopapplier', 'ftwrl', 'create',
  'bootstrap', 'config', 'upgrade', 'other']

// A separator the Redactor has no rule for: a record-separator symbol and a number.
const SEP = (i) => `\n␞␞${i}␞␞\n`
const BIG = 20 * 1024 * 1024

export function PromoteCard({ id, bundle }) {
  const truths = (bundle.annotations || []).filter((n) => n.truth)
  const [open, setOpen] = useState(false)
  const [name, setName] = useState('')
  const [title, setTitle] = useState('')
  const [kinds, setKinds] = useState({})
  const [nodes, setNodes] = useState({})
  const [words, setWords] = useState('')
  const [res, setRes] = useState(null)
  const [parts, setParts] = useState(null)
  const [show, setShow] = useState(false)
  const [busy, setBusy] = useState('')
  const [err, setErr] = useState('')
  const [done, setDone] = useState(null)
  if (!id || truths.length === 0) return null

  const preview = async () => {
    setErr(''); setRes(null); setParts(null); setDone(null)
    setBusy('Fetching the sources…')
    try {
      const texts = []
      let total = 0
      for (const s of bundle.sources) {
        const r = await fetch(logApi.rawURL(id, s.idx), { credentials: 'same-origin' })
        if (!r.ok) throw new Error(`could not read ${s.name}: ${r.status}`)
        const t = await r.text()
        total += t.length
        texts.push(t)
      }
      if (total > BIG) throw new Error(`these sources are ${(total / 1048576).toFixed(0)} MB; redacting that in the page would hang it. Cut them to the incident's window first (the Live view's collect can) and upload that.`)
      setBusy('Redacting…')
      // Sources, then the notes, then the names, all in one text so the mapping is shared.
      const segs = [...texts, ...truths.map((n) => n.text), ...truths.map((n) => nodes[n.id] || ''),
        ...bundle.sources.map((s) => s.name.replace(/\.[^.]+$/, '')), title]
      const joined = segs.map((t, i) => (i === 0 ? t : SEP(i) + t)).join('')
      // The bundle's own node names are host names, though nothing in a line marks them so.
      const knownHosts = [...new Set(bundle.sources.flatMap((s) => [s.node, s.name.replace(/\.[^.]+$/, '')]).filter(Boolean))]
      const out = redact(joined, { ...DEFAULT_OPTIONS, words, knownHosts })
      const split = []
      let rest = out.text
      for (let i = 1; i < segs.length; i++) {
        const at = rest.indexOf(SEP(i))
        if (at < 0) throw new Error('the Redactor changed a separator; nothing was sent')
        split.push(rest.slice(0, at))
        rest = rest.slice(at + SEP(i).length)
      }
      split.push(rest)
      setParts(split)
      setRes({ ...out, text: split.slice(0, texts.length).join('\n').slice(0, 4000) })
    } catch (e) {
      setErr(e.message)
    } finally {
      setBusy('')
    }
  }

  const send = async () => {
    if (!parts) return
    setErr(''); setBusy('Adding to the lab…')
    const n = bundle.sources.length
    const t = truths.length
    try {
      const d = await logApi.promote(id, {
        name, title: parts[n + 3 * t],
        files: bundle.sources.map((s, i) => ({ src: s.idx, name: parts[n + 2 * t + i] || `source-${i + 1}`, data: parts[i] })),
        actions: truths.map((note, i) => ({ note: note.id, do: kinds[note.id] || 'other', node: parts[n + t + i], by: parts[n + i] })),
      })
      setDone(d.case)
    } catch (e) {
      setErr(e.message)
    } finally {
      setBusy('')
    }
  }

  return (
    <div className="rounded-lg border bg-surface px-3 py-2 text-xs">
      <button className="flex w-full items-center gap-2 text-left" onClick={() => setOpen(!open)}>
        <Icon.Logs size={13} className="text-muted" />
        <span className="font-semibold text-fg">Add this bundle to the lab</span>
        <span className="text-muted">{truths.length} note(s) say what was done: the lab can check future readings against it.</span>
        <Icon.Chevron size={12} className={open ? 'ml-auto text-muted transition' : 'ml-auto -rotate-90 text-muted transition'} />
      </button>
      {open && (
        <div className="mt-2 space-y-2">
          <div className="grid gap-2 sm:grid-cols-2">
            <label className="space-y-0.5"><span className="text-muted">Case name</span>
              <input value={name} onChange={(e) => setName(e.target.value)} placeholder="pxc-member-killed" className="w-full rounded border bg-bg px-2 py-1" /></label>
            <label className="space-y-0.5"><span className="text-muted">What it is (redacted with the rest)</span>
              <input value={title} onChange={(e) => setTitle(e.target.value)} placeholder="PXC 8.0, three members, one killed" className="w-full rounded border bg-bg px-2 py-1" /></label>
          </div>
          {truths.map((n) => (
            <div key={n.id} className="flex flex-wrap items-center gap-2 rounded border bg-bg px-2 py-1">
              <span className="min-w-0 flex-1 truncate text-fg" title={n.text}>{n.incTitle ? `${n.incTitle}: ` : ''}{n.text}</span>
              <select value={kinds[n.id] || ''} onChange={(e) => setKinds({ ...kinds, [n.id]: e.target.value })} className="rounded border bg-surface px-1 py-0.5">
                <option value="">kind of action…</option>
                {KINDS.map((k) => <option key={k} value={k}>{k}</option>)}
              </select>
              <input value={nodes[n.id] || ''} onChange={(e) => setNodes({ ...nodes, [n.id]: e.target.value })} placeholder="node" className="w-28 rounded border bg-surface px-1 py-0.5" />
            </div>
          ))}
          <label className="block space-y-0.5"><span className="text-muted">Also mask these words (comma-separated: customer, product, schema names)</span>
            <input value={words} onChange={(e) => setWords(e.target.value)} className="w-full rounded border bg-bg px-2 py-1" /></label>
          <div className="flex flex-wrap items-center gap-2">
            <Button size="sm" variant="subtle" disabled={!!busy} onClick={preview}>Redact and preview</Button>
            <Button size="sm" disabled={!!busy || !parts || !name.trim() || truths.some((n) => !kinds[n.id])} onClick={send}>Add to the lab</Button>
            {busy && <span className="text-muted">{busy}</span>}
          </div>
          {res && (
            <div className="space-y-1">
              <p className="text-muted">Addresses, host names, e-mail addresses, user names and secrets are masked in the files, the notes and the names. Check the mapping; only the redacted text is sent. The first lines:</p>
              <RedactView res={res} showOriginals={show} onToggle={() => setShow(!show)} />
            </div>
          )}
          {err && <p className="text-status-crit">{err}</p>}
          {done && (
            <p className="text-status-ok">
              Added as <span className="font-mono">{done.case}</span>.{' '}
              {done.checks?.some((c) => c.missing?.length)
                ? `The redacted reading does not find everything the original did (missing: ${done.checks.flatMap((c) => c.missing || []).join(', ')}): the case is amber in the coverage matrix.`
                : 'The redacted reading finds what the original did: the case is green in the coverage matrix.'}
            </p>
          )}
        </div>
      )}
    </div>
  )
}
