// LogSummaryReading.jsx — the parts of Log Summary that make a reading checkable.
//
//   ClaimBadge      what kind of claim a finding is (recorded, inferred, absent, a note about
//                   what the log cannot show, or observed by DBCanvas) and how sure
//   ReadingExtras   under a finding: what supports it, what else fits, what settles it, what
//                   is missing from the bundle
//   FileView        the files themselves, every line explained: hover to read, click to pin
//
// The rule they share: no claim without the lines it rests on, and every line one
// click from what it means.

import { StatementsHere } from '../components/dbx/OpenInExplorer.jsx'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Icon } from '../components/Icons.jsx'
import { Button } from '../components/ui.jsx'
import { logApi, SEV_TEXT, SEV_MARK, SEV_LABEL, CLASS_LABEL, logStamp, logSay, logClock, logZone, nodeFill } from '../lib/logApi.js'
import { sendToScratchboard } from '../lib/scratch/bus.js'

// ---------------------------------------------------------------- claim kinds

export const KIND = {
  recorded: { label: 'Recorded', hint: 'A line in the log says this.', cls: 'border-fg/40 text-fg', pattern: 'border-solid' },
  inferred: { label: 'Inferred', hint: 'Read from the lines by a rule; the alternatives below are what else fits.', cls: 'border-primary/60 text-primary', pattern: 'border-solid' },
  absent: { label: 'Absent', hint: 'Something that would be in the log if the obvious alternative were true is not.', cls: 'border-status-warn/70 text-status-warn', pattern: 'border-dashed' },
  note: { label: 'Log limit', hint: 'What this kind of log cannot show; silence here is not evidence.', cls: 'border-border text-muted', pattern: 'border-dotted' },
  observed: { label: 'DBCanvas', hint: 'Not from the log: what the server answered, or what DBCanvas saw, when the log was read.', cls: 'border-accent/60 text-accent', pattern: 'border-solid' },
}
const CONF = {
  recorded: '', strong: 'strong', likely: 'likely', possible: 'possible',
}

export function ClaimBadge({ kind, confidence }) {
  const k = KIND[kind]
  if (!k) return null
  const c = CONF[confidence] || ''
  return (
    <span title={k.hint + (c ? ` Confidence: ${c}.` : '')}
      className={`inline-flex items-center gap-1 rounded-full border ${k.pattern} ${k.cls} px-1.5 py-px text-[10px] font-semibold uppercase tracking-wide`}>
      {k.label}{c && <span className="font-normal normal-case tracking-normal opacity-80">· {c}</span>}
    </span>
  )
}

export function CopyLine({ text }) {
  const [done, setDone] = useState(false)
  const shown = text.split('   #')
  return (
    <div className="group flex items-start gap-2 rounded-md bg-surface2 px-2 py-1 font-mono text-[11px]">
      <span className="min-w-0 flex-1 break-words">
        {shown[0]}
        {shown[1] && <span className="text-muted"> # {shown[1].trim()}</span>}
      </span>
      <button className="shrink-0 text-muted hover:text-fg" title="Copy the command" aria-label="Copy the command"
        onClick={() => { navigator.clipboard?.writeText(shown[0].trim()); setDone(true); setTimeout(() => setDone(false), 1200) }}>
        {done ? <Icon.Check size={12} /> : <Icon.Copy size={12} />}
      </button>
    </div>
  )
}

// ---------------------------------------------------------------- under a finding

// ReadingExtras is the drill-down of one finding. "What supports this?" lists the records it
// cites, each with its own lines; the rest is what the finding's records say about
// themselves.
export function ReadingExtras({ f, id, sources, onOpenLine, onEvidence }) {
  const [open, setOpen] = useState('')
  const [cited, setCited] = useState(null)
  const has = {
    supports: (f.events || []).length > 0,
    alts: (f.alternatives || []).length > 0,
    settle: (f.settle || []).length > 0,
    missing: (f.missing || []).length > 0,
  }
  useEffect(() => {
    if (open !== 'supports' || cited || !id) return
    // The cited events, read through the events endpoint filtered to their numbers' window.
    const nos = new Set(f.events)
    logApi.events(id, { limit: 500, offset: 0, fromTs: '', toTs: '', nos: [...nos] })
      .then((pg) => setCited((pg.events || []).filter((e) => nos.has(e.no))))
      .catch(() => setCited([]))
  }, [open, cited, id, f.events])
  if (!Object.values(has).some(Boolean)) return null
  const tab = (k, label, n) => has[k] && (
    <button key={k} onClick={() => setOpen(open === k ? '' : k)}
      className={`rounded-md border px-1.5 py-0.5 text-[11px] ${open === k ? 'border-primary bg-primary/10 text-primary' : 'bg-bg text-muted hover:text-fg'}`}>
      {label}{n ? ` (${n})` : ''}
    </button>
  )
  const name = (src) => sources.find((s) => s.idx === src)?.node || `#${src}`
  return (
    <div className="mt-2">
      <div className="flex flex-wrap gap-1.5">
        {tab('supports', 'What supports this?', (f.events || []).length)}
        {tab('alts', 'What else fits', (f.alternatives || []).length)}
        {tab('settle', 'Settle it', (f.settle || []).length)}
        {tab('missing', 'Missing here', (f.missing || []).length)}
      </div>
      {open === 'supports' && (
        <div className="mt-2 space-y-1">
          {!cited && <p className="text-[11px] text-muted">Reading…</p>}
          {cited?.length === 0 && <p className="text-[11px] text-muted">The cited records are outside this page of events.</p>}
          {cited?.map((e) => (
            <button key={e.no} onClick={() => onOpenLine?.(e.src, e.line, f.events)}
              className="flex w-full items-baseline gap-2 rounded-md px-2 py-1 text-left text-[11px] hover:bg-surface2">
              <span className={`w-3 shrink-0 font-bold ${SEV_TEXT[e.sev]}`}>{SEV_MARK[e.sev]}</span>
              <span className="w-28 shrink-0 font-mono text-muted">{logStamp(e.ts)}</span>
              <span className="flex shrink-0 items-center gap-1"><span className={`inline-block h-2 w-2 rounded-full ${nodeFill(e.src)}`} />{name(e.src)}</span>
              <span className="min-w-0 flex-1 truncate text-fg">{e.label}{e.message && e.message !== e.label ? ` — ${e.message}` : ''}</span>
              <span className="shrink-0 font-mono text-muted">line {e.line} →</span>
            </button>
          ))}
          {f.kind === 'inferred' && (
            <p className="px-2 pt-1 text-[11px] text-muted">An inference: these records are what it was read from, and "What else fits" is what the same records could also mean.</p>
          )}
        </div>
      )}
      {open === 'alts' && (
        <ul className="mt-2 list-disc space-y-0.5 pl-5 text-[11px] text-fg/90">
          {f.alternatives.map((a) => <li key={a}>{a}</li>)}
        </ul>
      )}
      {open === 'settle' && (
        <div className="mt-2 space-y-1">
          <p className="text-[11px] text-muted">Run on the server, for the minute around the record. What each one shows is after the #.</p>
          {f.settle.map((c) => <CopyLine key={c} text={c} />)}
          <PasteEvidence id={id} sources={sources} node={sources.find((s) => (f.sources || []).includes(s.idx))?.node} onDone={onEvidence} />
        </div>
      )}
      {open === 'missing' && (
        <ul className="mt-2 list-disc space-y-0.5 pl-5 text-[11px] text-fg/90">
          {f.missing.map((m) => <li key={m}>{m}</li>)}
        </ul>
      )}
    </div>
  )
}

// ---------------------------------------------------------------- the files

const ROW = 18 // px per line
const CHUNK = 500 // lines per request
const VIEW = 30 // rows in view

// noteAt finds the record a line belongs to, in notes sorted by first line.
function noteAt(notes, line) {
  let lo = 0, hi = notes.length - 1, best = null
  while (lo <= hi) {
    const mid = (lo + hi) >> 1
    if (notes[mid].from <= line) { best = notes[mid]; lo = mid + 1 } else hi = mid - 1
  }
  return best && best.to >= line ? best : null
}

const KIND_GLYPH = { event: null, noise: '·', unmatched: '?' }

// FileView shows one source at a time, every line with the record it belongs to. Hover a line
// to read what it is; click to pin it; j/k step through events, n/p through the records the
// focused finding cites.
export function FileView({ id, bundle, focus, onFinding, annotations, onAnnotations }) {
  const sources = bundle.sources
  const [src, setSrc] = useState(focus?.src ?? sources[0]?.idx ?? 0)
  const [total, setTotal] = useState(0)
  const [chunks, setChunks] = useState({}) // start → { lines }
  const [notes, setNotes] = useState([])
  const [top, setTop] = useState(0)
  const [hover, setHover] = useState(null)
  const [pinned, setPinned] = useState(null)
  const [jump, setJump] = useState('')
  const box = useRef(null)
  const loading = useRef(new Set())
  const cite = useMemo(() => new Set(focus?.cite || []), [focus])

  // A new source, or a new bundle: start over.
  useEffect(() => { setChunks({}); setNotes([]); setTotal(0); setPinned(null); loading.current = new Set() }, [id, src])
  useEffect(() => { if (focus && focus.src !== undefined && focus.src !== src) setSrc(focus.src) }, [focus]) // eslint-disable-line react-hooks/exhaustive-deps

  const load = useCallback(async (start) => {
    if (loading.current.has(start)) return
    loading.current.add(start)
    try {
      const r = await logApi.lines(id, src, start, start + CHUNK - 1)
      setTotal(r.total)
      setChunks((c) => ({ ...c, [start]: r.lines }))
      setNotes((old) => {
        const seen = new Set(old.map((n) => n.from))
        const merged = old.concat((r.notes || []).filter((n) => !seen.has(n.from)))
        merged.sort((a, b) => a.from - b.from)
        return merged
      })
    } catch { loading.current.delete(start) }
  }, [id, src])

  // Load what is in view, and the chunk after it.
  const first = Math.max(1, Math.floor(top / ROW) + 1)
  useEffect(() => {
    const need = [first, first + VIEW * 2].map((l) => Math.floor((l - 1) / CHUNK) * CHUNK + 1)
    for (const s of need) if (!chunks[s] && (!total || s <= total)) load(s)
  }, [first, chunks, total, load])

  const lineText = (n) => {
    const s = Math.floor((n - 1) / CHUNK) * CHUNK + 1
    return chunks[s]?.[n - s]
  }
  const scrollTo = useCallback((line) => {
    if (!box.current) return
    box.current.scrollTop = Math.max(0, (line - 6) * ROW)
  }, [])

  // Focus from outside ("What supports this?", an event's "open in the file"): scroll there and pin.
  useEffect(() => {
    if (!focus || focus.src !== src || !focus.line) return
    scrollTo(focus.line)
    const s = Math.floor((focus.line - 1) / CHUNK) * CHUNK + 1
    load(s).then(() => setPinned(focus.line))
  }, [focus, src, scrollTo, load])

  const shown = noteAt(notes, pinned ?? hover ?? -1)

  // Keyboard: j/k next/previous event record, n/p next/previous cited record, Esc unpin.
  const step = useCallback((dir, onlyCited) => {
    const cur = pinned ?? first
    const list = notes.filter((n) => (n.kind === 'event' && n.ev && (!onlyCited || cite.has(n.ev))) || (n.absent && (!onlyCited || cite.has(n.absent.ev))))
    const next = dir > 0 ? list.find((n) => n.from > cur) : [...list].reverse().find((n) => n.from < cur)
    if (next) { setPinned(next.from); scrollTo(next.from) }
  }, [pinned, first, notes, cite, scrollTo])
  const onKey = (e) => {
    if (e.target.tagName === 'INPUT') return
    if (e.key === 'j') step(1, false)
    else if (e.key === 'k') step(-1, false)
    else if (e.key === 'n') step(1, true)
    else if (e.key === 'p') step(-1, true)
    else if (e.key === 'Escape') setPinned(null)
    else return
    e.preventDefault()
  }

  const rows = []
  const last = Math.min(total || first + VIEW * 2, first + VIEW * 2)
  for (let n = first; n <= last; n++) {
    const note = noteAt(notes, n)
    const head = note && note.from === n
    const text = lineText(n)
    const ghost = head && note.absent
    const isCited = (note?.ev && cite.has(note.ev)) || (note?.absent && cite.has(note.absent.ev))
    const sel = shown && note && note.from === shown.from
    rows.push(
      <div key={n} style={{ position: 'absolute', top: (n - 1) * ROW, height: ROW, left: 0, right: 0 }}
        onMouseEnter={() => setHover(n)} onClick={() => setPinned(pinned === n ? null : n)}
        className={`flex cursor-pointer items-center whitespace-pre font-mono text-[11px] leading-[18px]
          ${sel ? 'bg-primary/15' : isCited ? 'bg-primary/[0.07]' : 'hover:bg-surface2'}
          ${note?.kind === 'noise' ? 'text-muted' : 'text-fg'}
          ${ghost ? 'border-t-2 border-dashed border-status-warn' : ''}`}
        title={ghost ? `Absent just before this line: ${note.absent.label}` : undefined}>
        <span className="w-12 shrink-0 select-none pr-2 text-right text-[10px] text-muted">{n}</span>
        <span className={`h-full w-1 shrink-0 ${note?.kind === 'event' && note.sev && note.sev !== 'info' ? { bad: 'bg-status-crit', warn: 'bg-status-warn', ok: 'bg-status-ok' }[note.sev] : 'bg-transparent'}`} />
        <span className={`w-5 shrink-0 select-none text-center font-bold ${note?.kind === 'event' ? SEV_TEXT[note.sev] : 'text-muted'}`}>
          {ghost ? <span className="text-status-warn">⌀</span> : head ? (note.kind === 'event' ? (isCited ? '●' : SEV_MARK[note.sev] || '·') : KIND_GLYPH[note.kind] || '') : ''}
        </span>
        <span className="min-w-0 flex-1 overflow-hidden text-ellipsis pr-2">{text ?? ''}</span>
      </div>,
    )
  }

  return (
    <div data-fileview className="grid grid-cols-1 gap-3 lg:grid-cols-[minmax(0,1.5fr)_minmax(0,1fr)]" tabIndex={0} onKeyDown={onKey}>
      <div className="min-w-0">
        <div className="mb-2 flex flex-wrap items-center gap-1.5 text-[11px]">
          {sources.map((s) => (
            <button key={s.idx} onClick={() => setSrc(s.idx)}
              className={`flex items-center gap-1.5 rounded-md border px-2 py-0.5 ${s.idx === src ? 'border-primary bg-primary/10 text-primary' : 'bg-bg text-muted hover:text-fg'}`}>
              <span className={`inline-block h-2 w-2 rounded-full ${nodeFill(s.idx)}`} />{s.node || s.name}
            </button>
          ))}
          <span className="ml-auto flex items-center gap-1">
            <input value={jump} onChange={(e) => setJump(e.target.value)} placeholder="line"
              onKeyDown={(e) => { if (e.key === 'Enter' && Number(jump) > 0) { scrollTo(Number(jump)); setPinned(Number(jump)) } }}
              className="w-16 rounded-md border bg-bg px-1.5 py-0.5 font-mono" aria-label="Go to line" />
            <span className="text-muted">{total ? `${total.toLocaleString()} lines` : ''}</span>
          </span>
        </div>
        <div ref={box} onScroll={(e) => setTop(e.currentTarget.scrollTop)} onMouseLeave={() => setHover(null)}
          className="relative h-[540px] overflow-auto rounded-lg border bg-bg" aria-label="Log file">
          <div style={{ height: Math.max(total, 1) * ROW, position: 'relative' }}>{rows}</div>
        </div>
        <p className="mt-1 text-[10px] text-muted">
          Hover a line to read it, click to pin. <kbd>j</kbd>/<kbd>k</kbd> next or previous event, <kbd>n</kbd>/<kbd>p</kbd> next or
          previous record the finding cites (●), <kbd>Esc</kbd> unpins. Grey lines were not made events; hovering says why.
        </p>
      </div>
      <div className="space-y-2">
        <LineExplain note={shown} pinned={pinned !== null} bundle={bundle} src={src} lineText={lineText} onFinding={onFinding} />
        {shown && pinned !== null && <LineNotes id={id} src={src} line={shown.from} notes={annotations} onNotes={onAnnotations} />}
      </div>
    </div>
  )
}

// LineNotes pins the reader's notes to one line of a source: they go into the report under
// "Notes on lines".
function LineNotes({ id, src, line, notes, onNotes }) {
  const [text, setText] = useState('')
  const [err, setErr] = useState('')
  if (!id || !onNotes) return null
  const mine = (notes || []).filter((n) => n.src === src && n.line === line && !n.incident)
  const send = async (body) => {
    setErr('')
    try { const d = await logApi.annotate(id, body); onNotes(d.annotations || []); return true } catch (e) { setErr(e.message); return false }
  }
  return (
    <div className="space-y-1 rounded-lg border bg-surface p-2 text-[11px]">
      {mine.map((n) => (
        <div key={n.id} className="flex items-start gap-2">
          <Icon.Pencil size={11} className="mt-0.5 text-muted" />
          <span className="flex-1 whitespace-pre-wrap text-fg">{n.text}</span>
          <button className="text-muted hover:text-status-crit" onClick={() => send({ delete: n.id })} aria-label="Delete the note"><Icon.Close size={11} /></button>
        </div>
      ))}
      <input value={text} onChange={(e) => setText(e.target.value)} placeholder={`A note on line ${line} (Enter to add)`}
        onKeyDown={async (e) => { e.stopPropagation(); if (e.key === 'Enter' && text.trim() && await send({ src, line, text })) setText('') }}
        className="w-full rounded border bg-bg px-2 py-1" />
      {err && <p className="text-status-crit">{err}</p>}
    </div>
  )
}

export function LineExplain({ note, pinned, bundle, src, lineText, onFinding }) {
  if (!note) {
    return (
      <div className="flex flex-col items-center justify-center gap-2 rounded-lg border border-dashed p-6 text-center text-xs text-muted">
        <Icon.Text size={28} className="opacity-40" />
        Hover a line, or click one to keep it here: what the record is, what it means given the lines around it, what else
        writes the same thing, and how to tell.
      </div>
    )
  }
  const source = bundle.sources.find((s) => s.idx === src)
  const name = source?.node || ''
  const at = source?.firstTs
  const findings = (note.cited || [])
  const a = note.absent
  const lines = []
  for (let n = note.from; n <= Math.min(note.to, note.from + 40); n++) lines.push(lineText(n) ?? '')
  const whole = []
  for (let n = note.from; n <= Math.min(note.to, note.from + 400); n++) whole.push(lineText(n) ?? '')
  return (
    <div className="space-y-2 rounded-lg border bg-surface p-3 text-xs">
      <div className="flex flex-wrap items-center gap-2">
        {note.kind === 'event'
          ? <span className={`font-bold ${SEV_TEXT[note.sev]}`}>{SEV_MARK[note.sev]} {SEV_LABEL[note.sev]}</span>
          : <span className="font-semibold text-muted">{note.kind === 'noise' ? 'Not an event' : 'Not recognised'}</span>}
        {note.class && <span className="rounded-full bg-accent/15 px-1.5 text-[10px] text-accent">{CLASS_LABEL[note.class] || note.class}</span>}
        <span className="font-mono text-[10px] text-muted">{name} · line {note.from}{note.to > note.from ? `–${note.to}` : ''}</span>
        {pinned && <span className="ml-auto text-[10px] text-muted"><Icon.Pin size={11} /> pinned</span>}
      </div>
      {a && (
        <div className="space-y-1 rounded-md border-2 border-dashed border-status-warn/70 bg-status-warn/[0.06] p-2">
          <div className="text-[10px] font-semibold uppercase tracking-wide text-status-warn">⌀ Absent just before this line</div>
          <div className="text-sm font-semibold text-fg">{a.label}</div>
          {a.reading && <p className="text-fg">{logSay(a.reading, at)}</p>}
          {a.meaning && <p className="text-fg/80">{logSay(a.meaning, at)}</p>}
          {a.alternatives?.length > 0 && (
            <div>
              <div className="mb-0.5 font-semibold text-muted">What could have ended it</div>
              <ul className="list-disc space-y-0.5 pl-5">{a.alternatives.map((x) => <li key={x}>{x}</li>)}</ul>
            </div>
          )}
          {a.settle?.length > 0 && (
            <div className="space-y-1">
              <div className="font-semibold text-muted">What tells them apart</div>
              {a.settle.map((c) => <CopyLine key={c} text={c} />)}
            </div>
          )}
          {a.cited?.length > 0 && (
            <div className="flex flex-wrap items-center gap-1">
              <span className="font-semibold text-muted">Findings that rest on it:</span>
              {a.cited.map((fid) => (
                <button key={fid} onClick={() => onFinding?.(fid)}
                  className="rounded-md border bg-bg px-1.5 py-0.5 font-mono text-[10px] hover:border-primary">{fid}</button>
              ))}
            </div>
          )}
        </div>
      )}
      <div className="text-sm font-semibold text-fg">{note.label}</div>
      {note.meaning && <p className="text-fg/90">{logSay(note.meaning, at)}</p>}
      {note.reading && (
        <p className="rounded-md border-l-2 border-primary bg-primary/[0.06] px-2 py-1 text-fg">
          <span className="font-semibold">Here: </span>{logSay(note.reading, at)}
        </p>
      )}
      {note.why && <p className="text-muted">{note.why}</p>}
      {note.alternatives?.length > 0 && (
        <div>
          <div className="mb-0.5 font-semibold text-muted">The same record is also written by</div>
          <ul className="list-disc space-y-0.5 pl-5">{note.alternatives.map((a) => <li key={a}>{a}</li>)}</ul>
        </div>
      )}
      {note.settle?.length > 0 && (
        <div className="space-y-1">
          <div className="font-semibold text-muted">What tells them apart</div>
          {note.settle.map((c) => <CopyLine key={c} text={c} />)}
        </div>
      )}
      <StatementsHere from="Log Summary" name={name} engine={source?.engine} stackId={source?.nodeId ? bundle.stackId : 0} nodeId={source?.nodeId} text={whole.join('\n')} />
      {findings.length > 0 && (
        <div>
          <div className="mb-0.5 font-semibold text-muted">Findings that rest on this record</div>
          <div className="flex flex-wrap gap-1">
            {findings.map((fid) => (
              <button key={fid} onClick={() => onFinding?.(fid)}
                className="rounded-md border bg-bg px-1.5 py-0.5 font-mono text-[10px] hover:border-primary">{fid}</button>
            ))}
          </div>
        </div>
      )}
      <div className="flex gap-2 pt-1">
        <Button size="sm" variant="subtle" onClick={() => sendToScratchboard({
          type: 'note', title: `${name} line ${note.from}`,
          input: `${lines.join('\n')}\n\n${note.label}${note.reading ? `\nHere: ${note.reading}` : ''}${note.meaning ? `\n${note.meaning}` : ''}`,
        })}>
          <Icon.Pencil size={13} /> Scratchboard
        </Button>
      </div>
    </div>
  )
}

// ---------------------------------------------------------------- story and incidents

const SEV_BAND = {
  bad: 'border-status-crit/70 bg-status-crit/[0.08]',
  warn: 'border-status-warn/70 bg-status-warn/[0.08]',
  ok: 'border-status-ok/60 bg-status-ok/[0.06]',
  info: 'border-border bg-fg/[0.04]',
}
export { SEV_BAND }

const span = (a, b) => (b > a ? `${logStamp(a, 0)} → ${logStamp(b, 0)}` : logStamp(a, 0))
const dur = (s) => (s < 1 ? '' : s < 90 ? `${Math.round(s)} s` : s < 5400 ? `${Math.round(s / 60)} min` : `${(s / 3600).toFixed(1)} h`)

// Story: one line per incident, in time order. Each line opens its incident, and hovering it
// lights the incident's band on the timeline.
export function Story({ incidents, sources, onOpen, onHover, quiet }) {
  if (!incidents?.length) {
    return quiet ? (
      <div className="rounded-xl border bg-surface px-4 py-3 text-sm text-fg">
        <span className="font-semibold">What happened: </span>nothing that adds up to an incident.
        <span className="text-muted"> The verdict below has the bundle-wide notes; silence in a log is shown on the timeline as gaps, not as health.</span>
      </div>
    ) : null
  }
  const name = (i) => sources.find((s) => s.idx === i)?.node || `#${i}`
  return (
    <div className="rounded-xl border bg-surface">
      <div className="border-b px-4 py-3">
        <div className="text-sm font-semibold text-fg">What happened</div>
        <div className="text-xs text-muted">One line per incident, in order. Each is built from records you can open: click one for its steps. Times: {logZone(incidents[0].from)}.</div>
      </div>
      <ol className="divide-y">
        {incidents.map((inc) => (
          <li key={inc.id}>
            <button onClick={() => onOpen(inc)} onMouseEnter={() => onHover?.(inc.id)} onMouseLeave={() => onHover?.(null)}
              className="flex w-full items-start gap-3 px-4 py-2 text-left hover:bg-surface2">
              <span className={`mt-0.5 w-3 shrink-0 font-bold ${SEV_TEXT[inc.sev]}`}>{SEV_MARK[inc.sev]}</span>
              <span className="w-44 shrink-0 font-mono text-[11px] text-muted">
                {span(inc.from, inc.to)}{dur(inc.to - inc.from) && <span className="block">{dur(inc.to - inc.from)}</span>}
              </span>
              <span className="min-w-0 flex-1">
                <span className="flex flex-wrap items-center gap-2">
                  <span className="text-sm font-semibold text-fg">{logSay(inc.title, inc.from)}</span>
                  <ClaimBadge kind={inc.kind} confidence={inc.confidence} />
                </span>
                <span className="mt-0.5 block text-xs text-fg/80">{logSay(inc.summary, inc.from)}</span>
                <span className="mt-1 flex flex-wrap gap-1">
                  {inc.sources.map((i) => (
                    <span key={i} className="flex items-center gap-1 text-[10px] text-muted">
                      <span className={`inline-block h-2 w-2 rounded-full ${nodeFill(i)}`} />{name(i)}
                    </span>
                  ))}
                  <span className="text-[10px] text-muted">· {inc.steps.length} step(s) · {inc.findings.length} finding(s)</span>
                </span>
              </span>
              <span className="shrink-0 self-center text-[11px] text-muted">open →</span>
            </button>
          </li>
        ))}
      </ol>
    </div>
  )
}

// IncidentPanel: the steps in time order, each with its record; then what else fits, what
// settles it, what is missing, and the findings it joins.
export function IncidentPanel({ inc, sources, onOpenLine, onFinding, onClose, onGenerate, id, onEvidence, notes, onNotes, confirms }) {
  const [tab, setTab] = useState('')
  if (!inc) return null
  const name = (i) => sources.find((s) => s.idx === i)?.node || `#${i}`
  const cite = inc.steps.map((s) => s.ev)
  const t = (k, label, n) => n > 0 && (
    <button key={k} onClick={() => setTab(tab === k ? '' : k)}
      className={`rounded-md border px-2 py-0.5 text-[11px] ${tab === k ? 'border-primary bg-primary/10 text-primary' : 'bg-bg text-muted hover:text-fg'}`}>
      {label} ({n})
    </button>
  )
  return (
    <div className={`rounded-xl border-2 ${SEV_BAND[inc.sev]} bg-surface`}>
      <div className="flex flex-wrap items-start gap-2 border-b px-4 py-3">
        <span className={`font-bold ${SEV_TEXT[inc.sev]}`}>{SEV_MARK[inc.sev]}</span>
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-2">
            <span className="text-sm font-semibold text-fg">{logSay(inc.title, inc.from)}</span>
            <ClaimBadge kind={inc.kind} confidence={inc.confidence} />
          </div>
          <div className="font-mono text-[11px] text-muted">{span(inc.from, inc.to)}{dur(inc.to - inc.from) ? ` · ${dur(inc.to - inc.from)}` : ''}</div>
        </div>
        {onGenerate && <Button size="sm" variant="subtle" onClick={() => onGenerate(inc)}><Icon.Sparkles size={13} /> Generate</Button>}
        <button className="text-muted hover:text-fg" onClick={onClose} aria-label="Close the incident"><Icon.Close size={16} /></button>
      </div>
      <ol className="px-2 py-2">
        {inc.steps.map((st, i) => (
          <li key={`${st.ev}-${i}`}>
            <button onClick={() => onOpenLine(st.src, st.line, cite)}
              className={`flex w-full items-baseline gap-2 rounded-md px-2 py-1 text-left text-[11px] hover:bg-surface2 ${st.kind === 'absent' ? 'border border-dashed border-status-warn/70' : ''}`}>
              <span className="w-5 shrink-0 text-right text-muted">{i + 1}</span>
              <span className="w-24 shrink-0 font-mono text-muted">{st.approx ? '~' : ''}{logStamp(st.ts, 0)}</span>
              <span className="flex w-24 shrink-0 items-center gap-1 truncate"><span className={`inline-block h-2 w-2 shrink-0 rounded-full ${nodeFill(st.src)}`} />{name(st.src)}</span>
              <span className="min-w-0 flex-1">
                <span className={`font-semibold ${st.kind === 'absent' ? 'text-status-warn' : SEV_TEXT[st.sev] === 'text-muted' ? 'text-fg' : SEV_TEXT[st.sev]}`}>
                  {st.kind === 'absent' ? '⌀ ' : ''}{st.label}
                </span>
                {st.text && <span className="block text-fg/80">{logSay(st.text, st.ts)}</span>}
              </span>
              <span className="shrink-0 font-mono text-muted">{st.kind === 'absent' ? 'before ' : ''}line {st.line} →</span>
            </button>
          </li>
        ))}
      </ol>
      {inc.similar?.length > 0 && (
        <div className="border-t px-4 py-2 text-[11px]">
          <div className="mb-1 font-semibold text-muted">Looks like a lab case, where the cause was known</div>
          {inc.similar.map((sm) => (
            <div key={sm.case} className="mb-1.5 rounded-md border bg-bg p-2">
              <div className="flex flex-wrap items-baseline gap-2">
                <span className="font-semibold text-fg">{sm.title}</span>
                <span className="font-mono text-muted">{sm.case}</span>
                <span className="ml-auto rounded-full bg-primary/10 px-1.5 text-primary">{Math.round(sm.score * 100)}% of record kinds shared</span>
              </div>
              <div className="mt-0.5 text-muted">Matched its incident "{sm.matched}". What was done there:</div>
              <ul className="mt-0.5 list-disc pl-5 text-fg/90">{sm.truth.map((x) => <li key={x}>{x}</li>)}</ul>
              {sm.missing?.length > 0 && (
                <div className="mt-0.5 text-muted">In the lab case but not here: {sm.missing.join(', ')}. A member's log missing from this bundle is the usual reason.</div>
              )}
            </div>
          ))}
        </div>
      )}
      <div className="border-t px-4 py-2">
        <div className="flex flex-wrap gap-1.5">
          {t('alts', 'What else fits', inc.alternatives?.length || 0)}
          {t('settle', 'Settle it', inc.settle?.length || 0)}
          {t('missing', 'Missing here', inc.missing?.length || 0)}
          {t('findings', 'Findings it joins', inc.findings.length)}
        </div>
        {tab === 'alts' && <ul className="mt-2 list-disc space-y-0.5 pl-5 text-[11px]">{inc.alternatives.map((a) => <li key={a}>{a}</li>)}</ul>}
        {tab === 'settle' && (
          <div className="mt-2 space-y-1">
            {inc.settle.map((c) => <CopyLine key={c} text={c} />)}
            <PasteEvidence id={id} sources={sources} node={sources.find((s) => inc.sources.includes(s.idx))?.node} onDone={onEvidence} />
          </div>
        )}
        {tab === 'missing' && <ul className="mt-2 list-disc space-y-0.5 pl-5 text-[11px]">{inc.missing.map((a) => <li key={a}>{a}</li>)}</ul>}
        {tab === 'findings' && (
          <div className="mt-2 flex flex-wrap gap-1">
            {inc.findings.map((f) => (
              <button key={f} onClick={() => onFinding(f)} className="rounded-md border bg-bg px-1.5 py-0.5 font-mono text-[10px] hover:border-primary">{f}</button>
            ))}
          </div>
        )}
        {confirms?.length > 0 && (
          <div className="mt-2 rounded-md border border-accent/40 bg-accent/[0.06] px-2 py-1 text-[11px]">
            <span className="mr-1 rounded bg-accent/15 px-1 font-semibold text-accent">DBCanvas</span>
            Confirmed by what DBCanvas did: {confirms.map((c) => `${c.title} at ${logClock(c.at)}${c.actor ? ` (by ${c.actor})` : ''}`).join('; ')}.
            <span className="text-muted"> The reading above is the logs' own; this only says it matches.</span>
          </div>
        )}
        <IncidentNotes id={id} inc={inc} notes={notes} onNotes={onNotes} />
        <p className="mt-2 text-[10px] text-muted">Click a step to open its record in the file. A dashed step (⌀) is a record that is absent: what would be there if the obvious alternative were true. Keys: j / k next and previous incident, g Generate, Esc close.</p>
      </div>
    </div>
  )
}

// IncidentNotes are the reader's notes on an incident: "confirmed: the service was restarted with
// systemctl restart". They travel with the bundle and go into the report; one marked as what
// was done makes the bundle a candidate lab case.
function IncidentNotes({ id, inc, notes, onNotes }) {
  const [text, setText] = useState('')
  const [truth, setTruth] = useState(false)
  const [err, setErr] = useState('')
  if (!id || !onNotes) return null
  const mine = (notes || []).filter((n) => n.incident === inc.id || (n.incFrom && Math.abs(n.incFrom - inc.from) < 2 && n.incTitle === inc.title))
  const send = async (body) => {
    setErr('')
    try { const d = await logApi.annotate(id, body); onNotes(d.annotations || []); return true } catch (e) { setErr(e.message); return false }
  }
  return (
    <div className="mt-2 space-y-1 text-[11px]">
      {mine.map((n) => (
        <div key={n.id} className="flex items-start gap-2 rounded-md border bg-bg px-2 py-1">
          <Icon.Pencil size={11} className="mt-0.5 text-muted" />
          <span className="flex-1 whitespace-pre-wrap text-fg">{n.text}{n.truth && <span className="ml-1 rounded-full bg-status-ok/15 px-1.5 text-[10px] text-status-ok">what was done</span>}</span>
          <button className="text-muted hover:text-status-crit" onClick={() => send({ delete: n.id })} aria-label="Delete the note"><Icon.Close size={11} /></button>
        </div>
      ))}
      <div className="flex flex-wrap items-center gap-2">
        <input value={text} onChange={(e) => setText(e.target.value)} placeholder="Add a note: what you know about this incident…"
          onKeyDown={async (e) => { if (e.key === 'Enter' && text.trim() && await send({ incident: inc.id, text, truth })) { setText(''); setTruth(false) } }}
          className="min-w-0 flex-1 rounded border bg-bg px-2 py-1" />
        <label className="flex items-center gap-1 text-muted"><input type="checkbox" checked={truth} onChange={(e) => setTruth(e.target.checked)} /> this is what was done</label>
        <Button size="sm" variant="subtle" disabled={!text.trim()} onClick={async () => { if (await send({ incident: inc.id, text, truth })) { setText(''); setTruth(false) } }}>Add note</Button>
      </div>
      {err && <p className="text-status-crit">{err}</p>}
    </div>
  )
}

// ---------------------------------------------------------------- Generate

// ReproPanel shows what Generate read from an incident: the actions, each with the records it
// came from, and four ways to use them (a checklist on the Scratchboard, a DBCanvas lab, a
// Performance Sim scenario, a runbook for the reader's own servers).
export function ReproPanel({ repro, onClose, onOpenLine, incident, bundleId, onOpenBundle }) {
  const [tab, setTab] = useState('plan')
  if (!repro) return null
  const copy = (t) => navigator.clipboard?.writeText(t)
  const tabs = [['plan', 'Steps'], ['lab', 'Lab'], ['sim', 'Performance Sim'], ['runbook', 'Runbook'], ['run', 'Run in DBCanvas']]
  const stepOf = (no) => incident?.steps.find((s) => s.ev === no)
  return (
    <div className="rounded-xl border-2 border-primary/50 bg-surface">
      <div className="flex flex-wrap items-center gap-2 border-b px-4 py-3">
        <Icon.Sparkles size={16} className="text-primary" />
        <div className="min-w-0 flex-1">
          <div className="text-sm font-semibold text-fg">Reproduce: {repro.title}</div>
          <div className="text-[11px] text-muted">Read from the incident's records by fixed rules: the same logs always give the same plan. What the logs do not say is listed under Lab as an assumption.</div>
        </div>
        <Button size="sm" variant="subtle" onClick={() => sendToScratchboard({ type: 'checklist', title: `Reproduce: ${repro.title}`, input: repro.checklist.join('\n') })}>
          <Icon.Check size={13} /> Checklist to Scratchboard
        </Button>
        <button className="text-muted hover:text-fg" onClick={onClose} aria-label="Close Generate"><Icon.Close size={16} /></button>
      </div>
      <div className="flex gap-1.5 px-4 pt-3">
        {tabs.map(([k, l]) => (
          <button key={k} onClick={() => setTab(k)}
            className={`rounded-md border px-2 py-0.5 text-[11px] ${tab === k ? 'border-primary bg-primary/10 text-primary' : 'bg-bg text-muted hover:text-fg'}`}>{l}</button>
        ))}
      </div>
      <div className="p-4 pt-3">
        {tab === 'plan' && (
          repro.actions.length === 0
            ? <p className="text-xs text-muted">Nothing in this incident maps to an action yet. It is shown as what happened, without a plan to cause it.</p>
            : (
              <ol className="space-y-2">
                {repro.actions.map((a, i) => (
                  <li key={i} className="rounded-lg border bg-bg p-2 text-xs">
                    <div className="flex flex-wrap items-baseline gap-2">
                      <span className="font-mono font-semibold text-primary">T+{Math.round(a.at)}s</span>
                      <span className="font-semibold text-fg">{a.node}</span>
                      <span className="rounded-full bg-accent/15 px-1.5 text-[10px] text-accent">{a.do}</span>
                      {a.hold > 0 && <span className="text-muted">for {Math.round(a.hold)} s</span>}
                    </div>
                    <div className="mt-1"><CopyLine text={a.cmd} /></div>
                    {a.undo && a.hold > 0 && <div className="mt-1 flex items-center gap-2 text-muted">then, after {Math.round(a.hold)} s:<div className="flex-1"><CopyLine text={a.undo} /></div></div>}
                    <p className="mt-1 text-fg/80">{logSay(a.why, a.atTs)}</p>
                    {a.expect?.length > 0 && (
                      <div className="mt-1 text-[11px]"><span className="font-semibold text-muted">Expect: </span>{a.expect.join(' · ')}</div>
                    )}
                    {a.steps?.length > 0 && (
                      <div className="mt-1 flex flex-wrap gap-1 text-[10px]">
                        <span className="text-muted">Read from:</span>
                        {a.steps.map((no) => {
                          const st = stepOf(no)
                          return st ? (
                            <button key={no} onClick={() => onOpenLine(st.src, st.line, [no])}
                              className="rounded border bg-surface px-1 font-mono hover:border-primary">{st.label} · line {st.line}</button>
                          ) : null
                        })}
                      </div>
                    )}
                  </li>
                ))}
              </ol>
            )
        )}
        {tab === 'lab' && (
          <div className="space-y-2 text-xs">
            <div className="font-semibold text-muted">Build the lab in DBCanvas</div>
            <CopyLine text={repro.up} />
            <div className="font-semibold text-muted">Assumptions</div>
            <ul className="list-disc space-y-0.5 pl-5">{repro.assumptions.map((x) => <li key={x}>{logSay(x, repro.actions[0]?.atTs)}</li>)}</ul>
          </div>
        )}
        {tab === 'sim' && (
          <div className="space-y-2 text-xs">
            {repro.perfsim ? (
              <>
                <p className="text-muted">Save as a file and run it on the lab with <code>dbcanvas perfsim run STACK --scenario FILE --wait</code>. Then collect the lab's logs and compare them with this incident.</p>
                <div className="relative">
                  <pre className="max-h-72 overflow-auto rounded-md bg-surface2 p-2 font-mono text-[11px]">{repro.perfsim}</pre>
                  <button className="absolute right-2 top-2 text-muted hover:text-fg" onClick={() => copy(repro.perfsim)} aria-label="Copy the scenario"><Icon.Copy size={13} /></button>
                </div>
              </>
            ) : <p className="text-muted">No step of this plan is a Performance Sim fault.</p>}
            {repro.manual?.length > 0 && (
              <>
                <div className="font-semibold text-muted">Run these by hand</div>
                <ul className="list-disc space-y-0.5 pl-5">{repro.manual.map((x) => <li key={x}>{x}</li>)}</ul>
              </>
            )}
          </div>
        )}
        {tab === 'run' && (
          <RunInDBCanvas repro={repro} incident={incident} bundleId={bundleId} onOpenLine={onOpenLine} onOpenBundle={onOpenBundle} />
        )}
        {tab === 'runbook' && (
          <div className="space-y-2 text-xs">
            <div className="flex gap-2">
              <Button size="sm" variant="subtle" onClick={() => copy(repro.runbook)}><Icon.Copy size={13} /> Copy Markdown</Button>
              <Button size="sm" variant="subtle" onClick={() => sendToScratchboard({ type: 'note', title: `Runbook: ${repro.title}`, input: repro.runbook })}>
                <Icon.Pencil size={13} /> Runbook to Scratchboard
              </Button>
            </div>
            <pre className="max-h-96 overflow-auto whitespace-pre-wrap rounded-md bg-surface2 p-3 font-mono text-[11px]">{repro.runbook}</pre>
          </div>
        )}
      </div>
    </div>
  )
}

// ---------------------------------------------------------------- Compare

// CompareCard pairs this bundle's incidents with another bundle's, or with each other: "same
// incident, different duration" is the usual question. Records are matched by kind
// and, when both bundles name the same nodes, by node.
export function CompareCard({ id, bundles, onOpenLine, onOpenBundle, onOpenIncident }) {
  const [open, setOpen] = useState(false)
  const [other, setOther] = useState('')
  const [res, setRes] = useState(null)
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const [expanded, setExpanded] = useState(null)
  useEffect(() => { setRes(null); setErr(''); setExpanded(null) }, [id])
  if (!id) return null
  const run = async (b) => {
    setBusy(true); setErr('')
    try { setRes(await logApi.compare(id, b || undefined)); setExpanded(null) } catch (e) { setErr(e.message) } finally { setBusy(false) }
  }
  const others = (bundles || []).filter((b) => b.id !== id)
  const t = (v) => (v == null ? '' : `T+${v}s`)
  if (!open) {
    return (
      <button onClick={() => setOpen(true)} className="self-start text-xs font-semibold text-primary hover:underline">
        Compare these incidents with another bundle, or with each other →
      </button>
    )
  }
  return (
    <div className="rounded-xl border bg-surface">
      <div className="flex flex-wrap items-center gap-2 border-b px-4 py-3">
        <div className="min-w-0 flex-1">
          <div className="text-sm font-semibold text-fg">Compare</div>
          <div className="text-xs text-muted">Each incident here beside the most similar one there, record by record, with how long each lasted.</div>
        </div>
        <select value={other} onChange={(e) => setOther(e.target.value)} className="rounded border bg-bg px-1.5 py-1 text-xs">
          <option value="">with each other (two of a kind)</option>
          {others.map((b) => <option key={b.id} value={b.id}>{b.label}</option>)}
        </select>
        <Button size="sm" onClick={() => run(other)} disabled={busy}>{busy ? 'Comparing…' : 'Compare'}</Button>
        <button className="text-muted hover:text-fg" onClick={() => { setOpen(false); setRes(null) }} aria-label="Close Compare"><Icon.Close size={16} /></button>
      </div>
      {err && <p className="px-4 py-2 text-xs text-status-crit">{err}</p>}
      {res && (
        <ol className="divide-y text-xs">
          {res.pairs.map((p, i) => (
            <li key={p.a.id} className="px-4 py-2">
              <div className="flex flex-wrap items-start gap-2">
                <button className="min-w-0 flex-1 text-left" onClick={() => setExpanded(expanded === i ? null : i)}>
                  <div className="font-semibold text-fg">
                    <span className={SEV_TEXT[p.a.sev]}>{SEV_MARK[p.a.sev]}</span> {p.a.title}
                    {p.b && <span className="font-normal text-muted"> ↔ {p.b.title}</span>}
                    {p.b && <span className="ml-2 rounded-full bg-surface2 px-1.5 text-[10px] text-muted">{Math.round(p.score * 100)}% alike</span>}
                  </div>
                  <div className="mt-0.5 text-fg/80">{p.saying}</div>
                </button>
                <button className="text-[11px] text-primary hover:underline" onClick={() => onOpenIncident?.(p.a)}>open</button>
                {p.b && res.same && <button className="text-[11px] text-primary hover:underline" onClick={() => onOpenIncident?.(p.b)}>open the other</button>}
                {p.b && !res.same && <button className="text-[11px] text-primary hover:underline" onClick={() => onOpenBundle?.(res.b)}>open that bundle</button>}
              </div>
              {expanded === i && p.rows?.length > 0 && (
                <table className="mt-2 w-full text-[11px]">
                  <thead className="text-left text-muted">
                    <tr><th className="py-0.5 pr-2">Record</th><th className="pr-2">Node</th><th className="pr-2 text-right">First</th><th className="pr-2 text-right">Second</th><th className="text-right">Δ</th></tr>
                  </thead>
                  <tbody>
                    {p.rows.map((r, j) => (
                      <tr key={j} className="border-t">
                        <td className="py-0.5 pr-2">
                          <button className="text-left hover:text-primary hover:underline" disabled={r.aEv == null}
                            onClick={() => r.aEv != null && onOpenLine(r.aSrc, r.aLine, [r.aEv])}>
                            {r.kind === 'absent' ? '⌀ ' : ''}{r.label}
                          </button>
                        </td>
                        <td className="pr-2 text-muted">{r.node}</td>
                        <td className="pr-2 text-right font-mono">{r.aAt != null ? t(r.aAt) : <span className="text-status-warn">not there</span>}</td>
                        <td className="pr-2 text-right font-mono">{r.bAt != null ? t(r.bAt) : <span className="text-status-warn">not there</span>}</td>
                        <td className="text-right font-mono">{r.aAt != null && r.bAt != null ? `${(r.bAt - r.aAt).toFixed(1)}s` : ''}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              )}
            </li>
          ))}
          {res.onlyB?.length > 0 && (
            <li className="px-4 py-2">
              <div className="font-semibold text-muted">Only in the other bundle</div>
              <ul className="list-disc pl-5">{res.onlyB.map((y) => <li key={y.id}>{y.title}</li>)}</ul>
            </li>
          )}
        </ol>
      )}
    </div>
  )
}

// ---------------------------------------------------------------- the lab

const COVER = {
  right: ['bg-status-ok/15 text-status-ok border-status-ok/40', 'reads right'],
  partial: ['bg-status-warn/15 text-status-warn border-status-warn/40', 'reads partly'],
  seen: ['bg-surface2 text-muted', 'case, no expectation'],
}

// LabCoverage is where the intuition comes from: the cases, topology against what
// was done, coloured by whether the reading found what the truth expects, and for any record
// kind or finding, the cases that exercise its rule. An empty cell is the to-do list.
export function LabCoverage() {
  const [open, setOpen] = useState(false)
  const [lab, setLab] = useState(null)
  const [q, setQ] = useState('')
  const [err, setErr] = useState('')
  useEffect(() => { if (open && !lab) logApi.lab().then(setLab).catch((e) => setErr(e.message)) }, [open, lab])
  if (!open) {
    return (
      <button onClick={() => setOpen(true)} className="self-start text-xs font-semibold text-primary hover:underline">
        Lab cases and coverage: where these readings are checked →
      </button>
    )
  }
  const cell = (t, k) => lab.cells.find((c) => c.topology === t && c.do === k)
  const rules = lab ? Object.entries(lab.rules).filter(([r]) => !q || r.toLowerCase().includes(q.toLowerCase())).sort(([a], [b]) => a.localeCompare(b)) : []
  return (
    <div className="rounded-xl border bg-surface">
      <div className="flex items-center gap-2 border-b px-4 py-3">
        <div className="min-w-0 flex-1">
          <div className="text-sm font-semibold text-fg">Lab cases and coverage</div>
          <div className="text-xs text-muted">Logs captured where the cause was known, read as uploads and checked against what was done. An empty cell has no case yet.</div>
        </div>
        <button className="text-muted hover:text-fg" onClick={() => setOpen(false)} aria-label="Close the lab"><Icon.Close size={16} /></button>
      </div>
      {err && <p className="px-4 py-2 text-xs text-status-crit">{err}</p>}
      {lab && (
        <div className="space-y-3 p-4 text-xs">
          <div className="overflow-x-auto">
            <table className="text-[11px]">
              <thead><tr><th className="pr-2 text-left text-muted">Topology</th>{lab.kinds.map((k) => <th key={k} className="px-1 text-muted">{k}</th>)}</tr></thead>
              <tbody>
                {lab.topologies.map((t) => (
                  <tr key={t}>
                    <td className="py-0.5 pr-2 font-semibold text-fg">{t}</td>
                    {lab.kinds.map((k) => {
                      const c = cell(t, k)
                      return (
                        <td key={k} className="px-1 py-0.5">
                          {c ? (
                            <span title={`${COVER[c.status][1]}: ${c.cases.join(', ')}${c.missing?.length ? ` — missing ${c.missing.join(', ')}` : ''}`}
                              className={`block rounded border px-1.5 text-center ${COVER[c.status][0]}`}>{c.cases.length}</span>
                          ) : <span className="block rounded border border-dashed px-1.5 text-center text-muted/50">·</span>}
                        </td>
                      )
                    })}
                  </tr>
                ))}
              </tbody>
            </table>
            <div className="mt-1 flex gap-3 text-[10px] text-muted">
              {Object.entries(COVER).map(([k, [cls, l]]) => <span key={k} className="flex items-center gap-1"><span className={`inline-block h-2.5 w-3 rounded border ${cls}`} />{l}</span>)}
            </div>
          </div>
          <div>
            <div className="flex items-center gap-2">
              <span className="font-semibold text-muted">Which cases exercise a rule</span>
              <input value={q} onChange={(e) => setQ(e.target.value)} placeholder="record kind or finding: crash, Election…" className="min-w-0 flex-1 rounded border bg-bg px-2 py-0.5" />
            </div>
            <ul className="mt-1 max-h-48 space-y-0.5 overflow-auto">
              {rules.map(([r, cs]) => <li key={r}><span className="text-fg">{r.replace(/^finding:/, 'finding ')}</span> <span className="text-muted">— {cs.join(', ')}</span></li>)}
            </ul>
          </div>
          <div>
            <div className="font-semibold text-muted">Cases ({lab.cases.length})</div>
            <ul className="mt-1 space-y-0.5">
              {lab.cases.map((c) => <li key={c.case}><span className="font-mono text-fg">{c.case}</span> <span className="text-muted">— {c.title}</span></li>)}
            </ul>
          </div>
        </div>
      )}
    </div>
  )
}

// ---------------------------------------------------------------- Run in DBCanvas

const RUN_PHASES = [
  ['deploy', 'Build the lab'], ['settle', 'Let it settle'], ['actions', 'Carry out the steps'],
  ['settle-after', 'Let it recover'], ['collect', 'Collect its logs'], ['match', 'Compare'],
]
const RUNNABLE = new Set(['kill', 'stop', 'restart', 'start', 'freeze', 'stopapplier', 'ftwrl', 'partition', 'switchover'])

// RunInDBCanvas carries Generate's plan out on a lab DBCanvas builds for it, and puts the
// lab's records beside the original's. It acts only on the stack it builds.
function RunInDBCanvas({ repro, incident, bundleId, onOpenLine, onOpenBundle }) {
  const [run, setRun] = useState(null)
  const [err, setErr] = useState('')
  const [busy, setBusy] = useState(false)
  const timer = useRef(null)

  const poll = useCallback((rid) => {
    clearTimeout(timer.current)
    logApi.run(rid).then((r) => {
      setRun(r)
      if (!r.done) timer.current = setTimeout(() => poll(rid), 3000)
    }).catch((e) => setErr(e.message))
  }, [])

  useEffect(() => {
    setRun(null); setErr('')
    if (!bundleId) return undefined
    logApi.runs(bundleId).then((rs) => {
      const r = (rs || []).find((x) => x.incident === repro.incident)
      if (r) { setRun(r); if (!r.done) poll(r.id) }
    }).catch(() => {})
    return () => clearTimeout(timer.current)
  }, [bundleId, repro.incident, poll])

  const start = async () => {
    setBusy(true); setErr('')
    try {
      const r = await logApi.runStart(bundleId, repro.incident)
      setRun(r); poll(r.id)
    } catch (e) { setErr(e.message) } finally { setBusy(false) }
  }

  const runnable = repro.actions.filter((a) => RUNNABLE.has(a.do))
  const leftOut = repro.actions.filter((a) => !RUNNABLE.has(a.do))
  const stepOf = (no) => incident?.steps.find((s) => s.ev === no)

  if (!run) {
    return (
      <div className="space-y-2 text-xs">
        <p className="text-fg/80">
          Builds a lab of <b>{repro.kind} {repro.version}</b> with {repro.labNodes?.length} member(s) ({repro.labNodes?.join(', ')}),
          waits for it, carries out the steps below on the lab's nodes at the same offsets, collects the lab's logs and
          compares them with this incident record for record. The lab is a new stack with a 4 h lifetime; nothing runs anywhere else.
        </p>
        <ul className="space-y-0.5">
          {runnable.map((a, i) => (
            <li key={i} className="font-mono text-[11px]">T+{Math.round(a.at)}s · {a.node} · {a.do}{a.hold > 0 ? ` for ${Math.round(a.hold)} s` : ''}</li>
          ))}
        </ul>
        {leftOut.length > 0 && (
          <p className="text-status-warn">Left out (a run cannot do these): {leftOut.map((a) => `${a.do} on ${a.node}`).join(', ')}. The match report will show their records as missing.</p>
        )}
        <p className="text-muted">A matching run reproduces the same lines; it does not prove the original had the same cause. A run that reproduces the incident is kept as a lab case, so the next incident like it shows what was done here.</p>
        {runnable.length === 0
          ? <p className="text-muted">Nothing in this plan is an action a run can carry out.</p>
          : <Button size="sm" onClick={start} disabled={busy || !bundleId}><Icon.Play size={13} /> {busy ? 'Starting…' : 'Run in DBCanvas'}</Button>}
        {err && <p className="text-status-crit">{err}</p>}
      </div>
    )
  }

  const at = RUN_PHASES.findIndex(([k]) => k === run.phase)
  const m = run.match
  return (
    <div className="space-y-3 text-xs">
      <div className="flex flex-wrap items-center gap-2">
        <span className="font-semibold text-fg">Lab {run.stack}</span>
        <span className="text-muted">started {logClock(run.started)}</span>
        {run.done && !run.error && <span className="text-muted">· the lab stays up until its lifetime ends; remove it in Stacks when you are done</span>}
      </div>
      <ol className="flex flex-wrap gap-1">
        {RUN_PHASES.map(([k, l], i) => {
          const state = run.phase === 'failed' && i === Math.max(at, 0) ? 'failed'
            : run.done && run.phase !== 'failed' ? 'done' : i < at ? 'done' : i === at ? 'now' : 'todo'
          const cls = { done: 'border-status-ok/40 bg-status-ok/10 text-status-ok', now: 'border-primary bg-primary/10 text-primary', failed: 'border-status-crit bg-status-crit/10 text-status-crit', todo: 'bg-bg text-muted' }[state]
          return <li key={k} className={`rounded-md border px-2 py-0.5 text-[11px] ${cls}`}>{state === 'now' && !run.done ? '● ' : ''}{l}</li>
        })}
      </ol>
      {run.error && <p className="rounded-md border border-status-crit/40 bg-status-crit/10 p-2 text-status-crit">{run.error}</p>}
      {run.actions?.length > 0 && (
        <div>
          <div className="mb-1 font-semibold text-muted">Steps carried out</div>
          <ul className="space-y-0.5">
            {run.actions.map((a, i) => (
              <li key={i} className="flex flex-wrap gap-2 font-mono text-[11px]">
                <span className="text-primary">T+{Math.round(a.at)}s</span>
                <span>{a.node}</span>
                <span>{a.isUndo ? `end of ${a.do}` : a.do}</span>
                {a.manual ? <span className="text-status-warn">left out</span>
                  : a.err ? <span className="text-status-crit">failed: {a.err}</span>
                    : a.ran ? <span className="text-status-ok">done {logClock(a.ran)}</span> : <span className="text-muted">waiting</span>}
              </li>
            ))}
          </ul>
        </div>
      )}
      {m && (
        <div className="space-y-2">
          <div className={`rounded-md border p-2 font-semibold ${m.reproduced ? 'border-status-ok/40 bg-status-ok/10 text-status-ok' : 'border-status-warn/40 bg-status-warn/10 text-status-warn'}`}>{m.summary}</div>
          <table className="w-full text-[11px]">
            <thead className="text-left text-muted">
              <tr><th className="py-0.5 pr-2">Record</th><th className="pr-2">Node → lab</th><th className="pr-2 text-right">Original</th><th className="pr-2 text-right">Lab</th><th className="pr-2 text-right">Δ</th><th /></tr>
            </thead>
            <tbody>
              {m.rows.map((r, i) => {
                const st = stepOf(r.origEv)
                return (
                  <tr key={i} className="border-t">
                    <td className="py-0.5 pr-2">
                      <button className="text-left hover:text-primary hover:underline" disabled={!st}
                        onClick={() => st && onOpenLine(st.src, st.line, [r.origEv])}>
                        {r.kind === 'absent' ? '⌀ ' : ''}{r.label}
                      </button>
                    </td>
                    <td className="pr-2 text-muted">{r.node === r.labNode ? r.node : `${r.node} → ${r.labNode}`}</td>
                    <td className="pr-2 text-right font-mono">{r.kind === 'absent' ? '—' : `T+${r.origAt}s`}</td>
                    <td className="pr-2 text-right font-mono">{r.found ? (r.kind === 'absent' ? 'absent too' : `T+${r.at}s`) : ''}</td>
                    <td className="pr-2 text-right font-mono">{r.found && r.kind !== 'absent' ? `${r.diff}s` : ''}</td>
                    <td className={r.found ? 'text-status-ok' : 'text-status-crit'}>{r.found ? '✓ written again' : '✕ missing'}</td>
                  </tr>
                )
              })}
            </tbody>
          </table>
          {m.new?.length > 0 && (
            <div>
              <div className="font-semibold text-muted">The lab also wrote</div>
              <ul className="list-disc pl-5">{m.new.map((n, i) => <li key={i}><span className={SEV_TEXT[n.sev] || ''}>{n.label}</span> <span className="text-muted">on {n.node} at T+{n.at}s</span></li>)}</ul>
            </div>
          )}
          <div className="flex flex-wrap items-center gap-2">
            {run.reproBundle && <Button size="sm" variant="subtle" onClick={() => onOpenBundle?.(run.reproBundle)}><Icon.Logs size={13} /> Open the lab's bundle</Button>}
            {run.labCase && <span className="text-status-ok">Kept as lab case {run.labCase}.</span>}
          </div>
        </div>
      )}
      {run.done && <Button size="sm" variant="subtle" onClick={start} disabled={busy}><Icon.Refresh size={13} /> Run again</Button>}
      <details>
        <summary className="cursor-pointer text-muted">Run log ({run.log?.length || 0})</summary>
        <ul className="mt-1 space-y-0.5 font-mono text-[11px]">
          {(run.log || []).map((l, i) => <li key={i} className={l.err ? 'text-status-crit' : ''}>{logClock(l.ts)} {l.text}</li>)}
        </ul>
      </details>
      {err && <p className="text-status-crit">{err}</p>}
    </div>
  )
}

// ---------------------------------------------------------------- pasting evidence back

// PasteEvidence takes the output of a "Settle it" command, run on the server, and adds it to
// the bundle as a source about that node. The bundle is read again: a silent end it covers is
// settled by it, and the page shows the new reading.
export function PasteEvidence({ id, sources, node, onDone }) {
  const [open, setOpen] = useState(false)
  const [text, setText] = useState('')
  const [who, setWho] = useState(node || sources[0]?.node || '')
  const [busy, setBusy] = useState(false)
  const [msg, setMsg] = useState('')
  const nodes = [...new Set(sources.filter((s) => s.flavour !== 'host').map((s) => s.node).filter(Boolean))]
  if (!id) return null
  if (!open) {
    return (
      <button onClick={() => setOpen(true)} className="mt-1 text-[11px] font-semibold text-primary hover:underline">
        Ran one? Paste the output here →
      </button>
    )
  }
  const send = async () => {
    setBusy(true); setMsg('')
    try {
      const d = await logApi.evidence(id, who, text)
      setText(''); setOpen(false)
      onDone?.(d)
    } catch (e) { setMsg(e.message) } finally { setBusy(false) }
  }
  return (
    <div className="mt-2 space-y-1.5 rounded-md border bg-bg p-2">
      <div className="flex flex-wrap items-center gap-2 text-[11px]">
        <span className="font-semibold text-muted">Output from</span>
        <select value={who} onChange={(e) => setWho(e.target.value)} className="rounded border bg-surface px-1 py-0.5">
          {nodes.map((n) => <option key={n} value={n}>{n}</option>)}
        </select>
        <span className="text-muted">journalctl or dmesg (ISO stamps, <code>-o short-iso</code> / <code>--time-format iso</code>, read exactly; others are taken as UTC), <code>SHOW REPLICA STATUS\G</code> (what the replica answers now), or <code>kubectl get events -o json</code>.</span>
      </div>
      <textarea value={text} onChange={(e) => setText(e.target.value)} rows={5} spellCheck={false}
        placeholder="2026-12-10T08:03:13+0000 db3 systemd[1]: mysqld.service: Main process exited, code=killed, status=9/KILL"
        className="w-full rounded border bg-surface p-1.5 font-mono text-[11px]" aria-label="Pasted output" />
      <div className="flex items-center gap-2">
        <Button size="sm" onClick={send} disabled={busy || !text.trim() || !who}>{busy ? 'Reading…' : 'Add to the bundle and re-read'}</Button>
        <Button size="sm" variant="subtle" onClick={() => setOpen(false)}>Cancel</Button>
        {msg && <span className="text-[11px] text-status-crit">{msg}</span>}
      </div>
    </div>
  )
}
