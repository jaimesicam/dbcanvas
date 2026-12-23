import { useEffect, useState } from 'react'
import { Button } from '../../components/ui.jsx'
import { Icon } from '../../components/Icons.jsx'
import { casesApi } from '../../lib/casesApi.js'
import { opdHowHelp, opdHowWord } from '../../lib/opdPass.js'
import { nudgeHandoff, sendHandoff } from '../../lib/handoff.js'
import { Popover, Problem } from '../k8s/timeParts.jsx'

// Small parts the pass view, the comparison and Effects share.

export const box = 'rounded-xl border bg-surface'

export function Head({ title, sub, children }) {
  return (
    <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5 border-b px-4 py-2.5">
      <div className="min-w-0 flex-1 basis-48">
        <h3 className="text-sm font-semibold text-fg [overflow-wrap:anywhere]">{title}</h3>
        {sub && <p className="text-xs text-muted [overflow-wrap:anywhere]">{sub}</p>}
      </div>
      {children}
    </div>
  )
}

// How says whether something was traced, read or worked out.
export function How({ how }) {
  if (!opdHowWord[how]) return null
  return <span title={opdHowHelp[how]} className={`whitespace-nowrap rounded-full border px-1.5 text-[10px] leading-4 text-muted ${how === 'inferred' ? 'border-dashed' : ''}`}>{opdHowWord[how]}</span>
}

export async function copyText(ctx, text, said) {
  try { await navigator.clipboard.writeText(text); ctx.notify?.(said || 'Copied.', 'ok') } catch { ctx.notify?.('The browser did not allow copying.', 'danger') }
}

export function PlaceLink({ ctx, at, children, title = 'Open this line of the operator’s source' }) {
  if (!at?.file) return null
  return (
    <button type="button" title={title} onClick={() => ctx.goto?.({ file: at.file, line: at.line, func: at.func })}
      className="max-w-full truncate rounded text-left font-mono text-[11px] text-primary hover:underline">
      {children || `${at.file}${at.line ? `:${at.line}` : ''}`}
    </button>
  )
}

// CaseMenu puts passes into an investigation: a new one or one of yours.
export function CaseMenu({ ctx, ids, label = 'Add to an investigation' }) {
  return <Popover label={label} title="Add this to an investigation">{() => <CaseBody ctx={ctx} ids={ids} />}</Popover>
}
function CaseBody({ ctx, ids }) {
  const [cases, setCases] = useState(null)
  const [title, setTitle] = useState('')
  const [err, setErr] = useState('')
  const [busy, setBusy] = useState(false)
  const [done, setDone] = useState(0) // the investigation it went into
  useEffect(() => {
    let over = false
    casesApi.list().then((r) => { if (!over) setCases(r?.cases || []) }).catch((e) => { if (!over) { setCases([]); setErr(e.message) } })
    return () => { over = true }
  }, [])
  const add = async (to) => {
    setBusy(true); setErr('')
    try { const r = await ctx.api.toCase({ ids, ...to }); setDone(r?.caseId || to.caseId || -1) } catch (e) { setErr(e.message) } finally { setBusy(false) }
  }
  if (done) return <p role="status">Added. <a className="text-primary hover:underline" href="#diagnose/analysis" onClick={() => { if (done > 0) { sendHandoff('case.open', String(done)); nudgeHandoff() } }}>Open the investigation</a></p>
  return (
    <>
      <form className="flex gap-1.5" onSubmit={(e) => { e.preventDefault(); add({ title: title.trim() }) }}>
        <input aria-label="Name of a new investigation" placeholder="A new investigation" value={title} onChange={(e) => setTitle(e.target.value)} className="min-w-0 flex-1 rounded-lg border bg-bg px-2 py-1 text-xs" />
        <Button size="sm" type="submit" disabled={busy}>Create</Button>
      </form>
      <div className="max-h-56 overflow-auto">
        {cases === null && <p className="text-muted">Loading…</p>}
        {(cases || []).map((c) => <button key={c.id} type="button" disabled={busy} onClick={() => add({ caseId: c.id })} className="block w-full truncate rounded-lg px-2 py-1.5 text-left hover:bg-surface2 disabled:opacity-50">{c.title}</button>)}
      </div>
      <Problem>{err}</Problem>
    </>
  )
}

// ReportButton: the pass as Markdown, to copy or to save.
export function ReportButton({ ctx, id }) {
  return (
    <Popover label="Report" title="This pass as a Markdown report">
      {(close) => <ReportBody ctx={ctx} id={id} close={close} />}
    </Popover>
  )
}
function ReportBody({ ctx, id, close }) {
  const [text, setText] = useState(null)
  const [err, setErr] = useState('')
  useEffect(() => {
    let over = false
    ctx.api.passReport(id).then((t) => { if (!over) setText(t) }).catch((e) => { if (!over) setErr(e.message) })
    return () => { over = true }
  }, [id]) // eslint-disable-line react-hooks/exhaustive-deps
  if (err) return <Problem>{err}</Problem>
  if (text === null) return <p className="text-muted">Writing it…</p>
  const save = () => {
    const url = URL.createObjectURL(new Blob([text], { type: 'text/markdown' }))
    const a = Object.assign(document.createElement('a'), { href: url, download: `pass-${String(id).replace(/[^\w.-]+/g, '-')}.md` })
    a.click()
    setTimeout(() => URL.revokeObjectURL(url), 1000)
    close()
  }
  return (
    <>
      <pre tabIndex={0} aria-label="The report" className="max-h-64 overflow-auto whitespace-pre-wrap rounded-lg border bg-bg p-2 font-mono text-[10px] leading-4">{text}</pre>
      <p className="text-muted">Secrets are masked in it.</p>
      <div className="flex gap-2">
        <Button size="sm" onClick={() => { copyText(ctx, text, 'The report is copied.'); close() }}><Icon.Copy size={12} />Copy</Button>
        <Button size="sm" variant="outline" onClick={save}>Save as a file</Button>
      </div>
    </>
  )
}

// useFullPass reads a pass whole, again when it ended, and once a second while it runs.
export function useFullPass(api, id, light) {
  const [v, setV] = useState({ id: '', pass: null, err: '' })
  const [turn, setTurn] = useState(0)
  const ended = light?.durMs >= 0
  useEffect(() => {
    if (!id || !api) return undefined
    let over = false
    let timer = null
    api.pass(id).then((p) => {
      if (over) return
      const pass = p?.pass || p
      setV({ id, pass, err: '' })
      if (pass && pass.durMs < 0) timer = setTimeout(() => setTurn((n) => n + 1), 1000)
    }).catch((e) => { if (!over) setV((x) => ({ id, pass: x.id === id ? x.pass : null, err: e.message })) })
    return () => { over = true; clearTimeout(timer) }
  }, [api, id, ended, light?.kept, turn])
  return v.id === id ? { ...v, again: () => setTurn((n) => n + 1) } : { id, pass: null, err: '', again: () => setTurn((n) => n + 1) }
}
