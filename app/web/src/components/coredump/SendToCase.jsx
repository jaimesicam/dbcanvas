// SendToCase.jsx — two small things the Core dump page adds to what it shows:
//
//   RevealText: a masked value with a Reveal ref (lib/coreSecrets.js) gets a Reveal button. The
//     value comes from POST …/readers/{rid}/reveal (admin only, written to the audit log), stays
//     on screen for 30 s and is hidden again; it is never kept, copied as text or sent anywhere.
//   SendToCase: "Send to an investigation" (spec 9; the mockup's button beside "Compare with
//     another core"): the verdict, chosen readers' sections or a wait root's chain go into a new or
//     an existing investigation as evidence, each linking back to this core's view
//     (POST /api/gdb/cores/{core}/investigation, coreinvestigation.go).

import { useEffect, useRef, useState } from 'react'
import { Button } from '../ui.jsx'
import { casesApi } from '../../lib/casesApi.js'
import { splitMasked, hasMaskRef, REVEAL_SECONDS } from '../../lib/coreSecrets.js'

// RevealText: text with its masked values; reveal(ref) → Promise<{value, showS}>.
export function RevealText({ text, reveal, mono = false }) {
  if (!reveal || !hasMaskRef(text)) return <span className={mono ? 'font-mono' : ''}>{text}</span>
  return (
    <span className={mono ? 'font-mono' : ''}>
      {splitMasked(text).map((p, i) => (p.ref ? <Masked key={i} bytes={p.bytes} ref_={p.ref} reveal={reveal} /> : <span key={i}>{p.text}</span>))}
    </span>
  )
}

function Masked({ bytes, ref_, reveal }) {
  const [shown, setShown] = useState(null) // { value, left }
  const [err, setErr] = useState('')
  const [busy, setBusy] = useState(false)
  const timer = useRef(null)
  useEffect(() => () => clearInterval(timer.current), [])
  const hide = () => { clearInterval(timer.current); setShown(null) }
  const go = async () => {
    setErr(''); setBusy(true)
    try {
      const r = await reveal(ref_)
      const secs = Math.min(Number(r?.showS) || REVEAL_SECONDS, REVEAL_SECONDS)
      setShown({ value: r?.value ?? '', left: secs })
      clearInterval(timer.current)
      timer.current = setInterval(() => setShown((s) => {
        if (!s || s.left <= 1) { clearInterval(timer.current); return null }
        return { ...s, left: s.left - 1 }
      }), 1000)
    } catch (e) {
      setErr(e.status === 403 ? 'Only an admin can reveal it' : e.message)
    } finally { setBusy(false) }
  }
  if (shown) {
    return (
      <span className="inline-flex flex-wrap items-center gap-1">
        <span className="rounded bg-warning/15 px-1 font-mono text-fg" data-revealed="1">{shown.value}</span>
        <span className="text-[10px] text-muted" aria-live="polite">hidden in {shown.left} s</span>
        <button type="button" onClick={hide} className="text-[10px] text-primary underline">Hide</button>
      </span>
    )
  }
  return (
    <span className="inline-flex flex-wrap items-center gap-1">
      <span>******** (set, {bytes} bytes)</span>
      <button type="button" onClick={go} disabled={busy}
        title="Show the value for 30 seconds. Needs the admin right; the reveal is written to the audit log."
        className="rounded border px-1 text-[10px] text-muted hover:bg-surface2 hover:text-fg disabled:opacity-50">
        {busy ? 'Revealing…' : 'Reveal'}
      </button>
      {err && <span className="text-[10px] text-danger">{err}</span>}
    </span>
  )
}

// SendToCase: a button with a small panel. what: { verdict?, sections?: [{reader, section?}],
// roots?: [id] } is sent as it is; with choices (the page header) the person ticks what to send:
// choices: [{ key, label, what }].
export function SendToCase({ api, coreId, what, choices, node, label = 'Send to an investigation', size = 'sm', variant = 'outline' }) {
  const [open, setOpen] = useState(false)
  const [cases, setCases] = useState(null)
  const [msg, setMsg] = useState('')
  const [done, setDone] = useState(0)
  const [picked, setPicked] = useState(() => new Set((choices || []).filter((c) => c.on).map((c) => c.key)))
  if (!api?.toCase) return null
  const toggle = () => {
    if (!open && choices) setPicked(new Set(choices.filter((c) => c.on).map((c) => c.key)))
    setOpen((v) => !v); setMsg(''); setDone(0)
    if (!cases) casesApi.list().then((r) => setCases(r.cases || [])).catch((e) => setMsg(e.message))
  }
  const body = () => {
    if (!choices) return what
    const b = { verdict: false, sections: [], roots: [] }
    for (const c of choices) {
      if (!picked.has(c.key)) continue
      if (c.what.verdict) b.verdict = true
      b.sections.push(...(c.what.sections || []))
      b.roots.push(...(c.what.roots || []))
    }
    return b
  }
  const send = async (caseId) => {
    const b = body()
    if (!b?.verdict && !b?.sections?.length && !b?.roots?.length) { setMsg('Choose something to send.'); return }
    setMsg('Sending…')
    try {
      const r = await api.toCase(coreId, { ...b, caseId, node })
      setDone(r.caseId)
      setMsg(`${r.added?.length || 0} item${r.added?.length === 1 ? '' : 's'} added${r.skipped?.length ? `; ${r.skipped.join('; ')}` : ''}.`)
      setCases(null)
    } catch (e) { setMsg(e.message) }
  }
  return (
    <span className="relative inline-block">
      <Button size={size} variant={variant} aria-expanded={open} onClick={toggle}>{label}</Button>
      {open && (
        <div role="dialog" aria-label={label} className="absolute right-0 z-30 mt-1 w-72 space-y-1 rounded-md border bg-surface p-2 text-xs shadow-lg">
          {choices && (
            <fieldset className="space-y-0.5 border-b pb-1.5">
              <legend className="mb-1 text-muted">What to send (masked values stay masked)</legend>
              {choices.map((c) => (
                <label key={c.key} className="flex items-center gap-1.5">
                  <input type="checkbox" checked={picked.has(c.key)}
                    onChange={() => setPicked((p) => { const n = new Set(p); if (n.has(c.key)) n.delete(c.key); else n.add(c.key); return n })} />
                  <span className="truncate">{c.label}</span>
                </label>
              ))}
            </fieldset>
          )}
          <div className="text-muted">To</div>
          <button type="button" className="block w-full rounded px-2 py-1 text-left hover:bg-surface2" onClick={() => send(0)}>A new investigation</button>
          {(cases || []).map((c) => (
            <button key={c.id} type="button" className="block w-full truncate rounded px-2 py-1 text-left hover:bg-surface2" onClick={() => send(c.id)}>{c.title}</button>
          ))}
          {cases === null && !msg && <div className="px-2 py-1 text-muted" role="status">Loading…</div>}
          {msg && (
            <div className="px-2 py-1 text-muted" role="status">
              {msg}
              {done > 0 && <button type="button" className="ml-2 underline" onClick={() => { location.hash = 'diagnose/analysis' }}>open Investigations</button>}
            </div>
          )}
        </div>
      )}
    </span>
  )
}

// coreCaseChoices: what the header's panel offers: the verdict, each wait root's chain, each read
// reader's sections.
export function coreCaseChoices({ verdict, waits, readers }) {
  const out = []
  if (verdict) out.push({ key: 'verdict', label: 'The verdict', what: { verdict: true }, on: true })
  for (const r of (waits?.roots || []).slice(0, 8)) {
    out.push({ key: `root:${r.id}`, label: `What waits on ${r.label || r.id}${r.behind ? ` (${r.behind})` : ''}`, what: { roots: [r.id] } })
  }
  for (const r of readers || []) {
    if (r.state !== 'done') continue
    out.push({ key: `reader:${r.id}`, label: `${r.title || r.id}`, what: { sections: [{ reader: r.id }] } })
  }
  return out
}
