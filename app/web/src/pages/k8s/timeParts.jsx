import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Icon } from '../../components/Icons.jsx'
import { Button, inputCls } from '../../components/ui.jsx'
import { casesApi } from '../../lib/casesApi.js'
import { k8sTimeApi } from '../../lib/k8sApi.js'
import { changeText, count, entryText, markTone } from '../../lib/k8sTime.js'
import { usePageVisible } from '../../lib/usePolling.jsx'

// Small parts the views of time share (Strip, JournalView, HistoryTab, Compare, Recordings).

export const smallField = `${inputCls} w-auto py-1 text-xs`

// The colours of a change, on the strip and in the tables.
export const MARK_FILL = { bad: 'var(--danger)', warn: 'var(--warning)', ok: 'var(--success)', new: 'var(--info)', gone: 'var(--muted)', '': 'var(--muted)' }
export const MARK_WORD = { bad: 'broken', warn: 'changing', ok: 'healthy again', new: 'created', gone: 'deleted', '': 'changed' }

export function MarkDot({ entry, tone = markTone(entry) }) {
  return <span role="img" aria-label={MARK_WORD[tone]} title={MARK_WORD[tone]} className="mt-[5px] inline-block h-2 w-2 shrink-0 rounded-full"
    style={tone === 'gone' ? { border: '1.5px dashed var(--muted)' } : { background: MARK_FILL[tone], opacity: tone === '' ? 0.6 : 1 }} />
}

// ObjectName is what an entry is about, in two lines.
export function ObjectName({ entry: e }) {
  if (!e.name) return <span className="text-muted">{e.op === 'gap' ? 'The whole cluster' : 'This moment'}</span>
  return (
    <span className="block min-w-0">
      <span className="block truncate text-[11px] text-muted">{e.kind}{e.ns ? ` · ${e.ns}` : ''}</span>
      <span className="block truncate font-medium text-fg" title={e.name}>{e.name}</span>
    </span>
  )
}

// Changes is what an entry changed, value by value.
export function Changes({ entry, cap = 3 }) {
  if (entry.op !== 'mod' || !entry.changes?.length) return <span>{entryText(entry)}</span>
  const list = entry.changes.slice(0, cap)
  const more = entry.changes.length - list.length
  return (
    <span>
      {list.map((c, i) => (
        <span key={c.key} className={c.tone === 'bad' ? 'text-danger' : c.tone === 'warn' ? 'text-warning' : ''}>{i > 0 && <span className="text-muted">; </span>}{changeText(c)}</span>
      ))}
      {more > 0 && <span className="text-muted">; and {more} more</span>}
    </span>
  )
}

// Popover is a button and a small panel beside it. children may be a function given close().
export function Popover({ label, title, icon, children, width = 'w-72', align = 'right', variant = 'outline', disabled, why }) {
  const [open, setOpen] = useState(false)
  const [up, setUp] = useState(false)
  const box = useRef(null)
  const panel = useRef(null)
  // The recorder stands at the foot of the page: there it opens upwards.
  useLayoutEffect(() => {
    if (!open || !panel.current) return
    const r = box.current.getBoundingClientRect()
    setUp(r.bottom + panel.current.offsetHeight + 12 > innerHeight && r.top > innerHeight - r.bottom)
  }, [open])
  useEffect(() => {
    if (!open) return undefined
    const down = (e) => { if (!box.current?.contains(e.target)) setOpen(false) }
    const key = (e) => { if (e.key === 'Escape') { e.stopPropagation(); setOpen(false); box.current?.querySelector('button')?.focus() } }
    addEventListener('pointerdown', down, true)
    addEventListener('keydown', key, true)
    return () => { removeEventListener('pointerdown', down, true); removeEventListener('keydown', key, true) }
  }, [open])
  return (
    <span ref={box} className="relative inline-block" onKeyDown={(e) => { if (open) e.stopPropagation() }}>
      <Button size="sm" variant={variant} aria-expanded={open} aria-haspopup="dialog" title={title} aria-label={typeof label === 'string' ? undefined : title} disabled={disabled} why={why} onClick={() => setOpen((v) => !v)}>{icon}{label}</Button>
      {open && (
        <div ref={panel} role="dialog" aria-label={title || label} className={`absolute ${align === 'right' ? 'right-0' : 'left-0'} ${up ? 'bottom-full mb-1' : 'top-full mt-1'} z-40 ${width} max-w-[90vw] space-y-2 rounded-xl border bg-surface p-3 text-xs shadow-xl`}>
          {typeof children === 'function' ? children(() => setOpen(false)) : children}
        </div>
      )}
    </span>
  )
}

export function Problem({ children }) {
  return children ? <p role="alert" className="text-xs text-danger">{children}</p> : null
}

// SendToCase sends a window of the recording, a moment or an object at a moment to an
// investigation. what: { from, to } or { at, uid }.
export function SendToCase({ src, what, label = 'Send to an investigation', title, align = 'right' }) {
  return <Popover label={label} title={title} align={align}>{() => <SendBody src={src} what={what} />}</Popover>
}

export function SendBody({ src, what }) {
  const [cases, setCases] = useState(null)
  const [note, setNote] = useState('')
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const [done, setDone] = useState(null)
  useEffect(() => {
    let over = false
    casesApi.list().then((r) => { if (!over) setCases(r?.cases || []) }).catch((e) => { if (!over) { setCases([]); setErr(e.message) } })
    return () => { over = true }
  }, [])
  const send = async (id) => {
    setBusy(true); setErr('')
    try {
      const to = id || (await casesApi.create('')).id
      setDone(await k8sTimeApi.evidence(src, { investigation: to, ...what, note: note.trim() || undefined }))
    } catch (e) { setErr(e.message) } finally { setBusy(false) }
  }
  if (done) {
    return (
      <div role="status" className="space-y-1">
        <p>{done.added?.length ? `Sent to ${done.case?.title || 'the investigation'}.` : 'Nothing was added.'}</p>
        {done.recording && <p className="text-muted">The window was kept as the recording {done.recording.name}, so the link in it goes on working.</p>}
        {done.skipped?.length > 0 && <p className="text-muted">{done.skipped.join('; ')}</p>}
        <button type="button" className="text-primary underline" onClick={() => { location.hash = 'diagnose/analysis' }}>Open Investigations</button>
      </div>
    )
  }
  return (
    <>
      <label className="block text-muted">A note to go with it
        <input className={`${inputCls} mt-1 py-1 text-xs`} value={note} maxLength={500} onChange={(e) => setNote(e.target.value)} placeholder="Optional" />
      </label>
      <div className="max-h-56 overflow-auto">
        <button type="button" disabled={busy} className="block w-full rounded px-2 py-1 text-left hover:bg-surface2 disabled:opacity-50" onClick={() => send(0)}>A new investigation</button>
        {(cases || []).map((c) => (
          <button key={c.id} type="button" disabled={busy} className="block w-full truncate rounded px-2 py-1 text-left hover:bg-surface2 disabled:opacity-50" onClick={() => send(c.id)}>{c.title || 'Untitled'}</button>
        ))}
      </div>
      {(cases === null || busy) && <p role="status" className="text-muted">{busy ? 'Sending…' : 'Loading…'}</p>}
      <Problem>{err}</Problem>
    </>
  )
}

export function saveFile(name, text, type = 'text/csv') {
  const a = document.createElement('a')
  a.href = URL.createObjectURL(new Blob([text], { type }))
  a.download = name
  a.click()
  setTimeout(() => URL.revokeObjectURL(a.href), 10000)
}
export const fileName = (s) => String(s || 'cluster').replace(/[^A-Za-z0-9._-]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 80) || 'cluster'

export const changes = (n) => count(n, 'change')

// useWidth is an element's width in px, kept up to date.
export function useWidth(ref, start = 1000) {
  const [w, setW] = useState(start)
  useEffect(() => {
    const el = ref.current
    if (!el) return undefined
    const read = () => setW(Math.max(80, Math.floor(el.clientWidth)))
    read()
    const o = new ResizeObserver(read)
    o.observe(el)
    return () => o.disconnect()
  }, [ref])
  return w
}

export function CopyButton({ text, title = 'Copy' }) {
  const [done, setDone] = useState(false)
  return (
    <button type="button" title={title} aria-label={title} disabled={!text} className="rounded p-1 text-muted hover:bg-surface2 hover:text-fg disabled:opacity-40"
      onClick={async () => { try { await navigator.clipboard.writeText(text) } catch { /* no clipboard here */ } setDone(true); setTimeout(() => setDone(false), 1200) }}>
      {done ? <Icon.Check size={13} /> : <Icon.Copy size={13} />}
    </button>
  )
}

// Window is a dialog over the page. It closes on Escape and on a press outside it.
// A page that is left stays mounted: its dialog must not lie over the next one.
export function Window(props) {
  return usePageVisible() ? <WindowBox {...props} /> : null
}

function WindowBox({ title, sub, onClose, wide, children }) {
  const box = useRef(null)
  useEffect(() => {
    const back = document.activeElement
    if (!box.current?.contains(document.activeElement)) box.current?.querySelector('input, textarea, select, button')?.focus()
    return () => back?.focus?.({ preventScroll: true })
  }, [])
  const key = (e) => {
    e.stopPropagation()
    if (e.key === 'Escape') { onClose?.(); return }
    if (e.key !== 'Tab') return
    const all = [...box.current.querySelectorAll('a[href], button:not(:disabled), input, select, textarea, [tabindex="0"]')].filter((x) => x.offsetParent !== null)
    const at = all.indexOf(document.activeElement)
    if (e.shiftKey ? at <= 0 : at === all.length - 1) { e.preventDefault(); all.at(e.shiftKey ? -1 : 0)?.focus() }
  }
  const view = (
    <div className="fixed inset-0 z-[90] flex items-start justify-center overflow-hidden bg-black/40 p-4 pt-[6vh]" onMouseDown={(e) => { if (e.target === e.currentTarget) onClose?.() }}>
      <div ref={box} role="dialog" aria-modal="true" aria-label={title} onKeyDown={key} className={`flex max-h-[86vh] w-full flex-col rounded-2xl border bg-surface shadow-xl ${wide ? 'max-w-5xl' : 'max-w-xl'}`}>
        <header className="flex items-start gap-3 border-b px-4 py-3">
          <div className="min-w-0 flex-1"><h2 className="text-base font-semibold text-fg">{title}</h2>{sub && <p className="text-xs text-muted">{sub}</p>}</div>
          <button type="button" aria-label="Close" title="Close (Esc)" onClick={onClose} className="rounded p-1 text-muted hover:bg-surface2 hover:text-fg"><Icon.Close size={15} /></button>
        </header>
        <div className="min-h-0 flex-1 overflow-auto px-4 py-3">{children}</div>
      </div>
    </div>
  )
  return typeof document === 'undefined' ? view : createPortal(view, document.body)
}
