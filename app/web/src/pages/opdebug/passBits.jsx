import { useState } from 'react'
import { howOf, TONES } from '../../lib/opdPasses.js'
import { hasSource } from '../../lib/opdShell.js'
import { Spin } from '../k8s/LogBits.jsx'

// Small parts the panels of the Passes tab share.

export const linkCls = 'whitespace-nowrap text-xs font-medium text-primary hover:underline disabled:cursor-not-allowed disabled:opacity-60 disabled:hover:no-underline'

// Section is a card with a head: a title, a line under it, and what stands on the right.
export function Section({ id, title, sub, action, children, className = '' }) {
  return (
    <section aria-labelledby={id} className={`ui-card min-w-0 rounded-xl border bg-surface ${className}`}>
      <div className="ui-card-head flex flex-wrap items-center gap-x-3 gap-y-2 border-b px-4 py-3">
        <div className="min-w-0 flex-1 basis-52">
          <h3 id={id} className="text-sm font-semibold text-fg">{title}</h3>
          {sub && <p className="text-xs text-muted">{sub}</p>}
        </div>
        {action}
      </div>
      {children}
    </section>
  )
}

// How is the word that says how a reason is known.
export function How({ how }) {
  const h = howOf(how)
  return <span title={h.says} className={`shrink-0 rounded-full border px-1.5 text-[10px] leading-4 text-muted ${how === 'traced' ? 'border-primary/40' : how === 'read' ? '' : 'border-dashed'}`}>{h.word}</span>
}

export function ToneDot({ tone }) {
  const t = TONES[tone] || TONES.quiet
  return <span role="img" aria-label={t.word} title={t.word} className={`h-2 w-2 shrink-0 rounded-full ${tone === 'running' ? 'animate-pulse' : ''}`} style={tone === 'quiet' ? { border: '1.5px solid var(--muted)' } : { background: t.fill }} />
}

// FindCode opens the statement that wrote a log line. When more than one could have, it lists them.
// It is not there for an operator DBCanvas has no source of.
export function FindCode({ ctx, line, label = 'Open the code that wrote it', className = linkCls }) {
  const [at, setAt] = useState({ of: '', busy: false, matches: null, err: '' })
  const mine = at.of === line ? at : { busy: false, matches: null, err: '' }
  if (!hasSource(ctx.target)) return null
  const go = async (e) => {
    e?.stopPropagation()
    setAt({ of: line, busy: true, matches: null, err: '' })
    try {
      const r = await ctx.api.fromLog(line)
      const m = r?.matches || []
      const sure = m.length === 1 || (m.length > 1 && m[0].score > 0 && m[0].score >= 1.5 * (m[1].score || 0))
      if (sure) ctx.goto({ file: m[0].file, line: m[0].line, func: m[0].func })
      setAt({ of: line, busy: false, matches: sure ? null : m, err: m.length ? '' : 'No statement of the operator writes this text. It may come from a library.' })
    } catch (x) { setAt({ of: line, busy: false, matches: null, err: x.message }) }
  }
  return (
    <span className="inline-block min-w-0 align-top">
      <button type="button" disabled={!line || mine.busy} onClick={go} className={`inline-flex items-center gap-1.5 ${className}`}>{label}{mine.busy && <Spin label="Searching the source" />}</button>
      {mine.err && <span role="alert" className="block text-[11px] text-muted">{mine.err}</span>}
      {mine.matches?.length > 1 && (
        <span className="mt-1 block text-[11px] text-muted">
          {mine.matches.length} places could have written it:
          {mine.matches.slice(0, 6).map((m) => (
            <button key={`${m.file}:${m.line}`} type="button" title={m.text} onClick={(e) => { e.stopPropagation(); ctx.goto({ file: m.file, line: m.line, func: m.func }) }} className="block max-w-full truncate font-mono text-primary hover:underline">{m.file}:{m.line}</button>
          ))}
        </span>
      )}
    </span>
  )
}
