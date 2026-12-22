// Sections.jsx — a reader's result, drawn generically: the envelope's sections (table, kv, text)
// with every value marked read, inferred or absent and the why on hover or focus; and each
// reader's "By hand" (the gdb command for this core and the stand-alone script).
//
// Nothing here knows what a reader reads. A new reader needs no new component: it says what it
// found in sections, and this draws them.

import { Fragment, useEffect, useRef, useState } from 'react'
import { Icon } from '../Icons.jsx'
import { Badge, Button } from '../ui.jsx'
import { StatusPill } from '../StatusPill.jsx'
import { Hint } from '../Tooltip.jsx'
import {
  cellOf, show, MARK, sectionAsText, readerState, gdbCommand, scriptFile, NEEDS_TEXT, COST_TEXT, KIND_TONE,
} from '../../lib/coreModel.js'
import { scriptUrl } from '../../lib/coreApi.js'
import { RevealText, SendToCase } from './SendToCase.jsx'
import { hasMaskRef, hasMaskNoRef } from '../../lib/coreSecrets.js'

// ---------------------------------------------------------------- small parts

// Marked is one value with its mark. "read" is the plain case and carries no mark; "inferred"
// says so in a word beside the value; "absent" shows the word instead of a value. The why is a
// tooltip on a focusable element, so the keyboard reaches it as the pointer does.
export function Marked({ cell, mono = false, reveal, rerun }) {
  const c = cellOf(cell)
  const text = show(c.value)
  // a masked value the app can reveal (spec 12): Reveal beside it; one with no ref kept here:
  // "Run the reader again to reveal"
  if (reveal && c.state !== 'absent' && (hasMaskRef(text) || (rerun && hasMaskNoRef(text)))) return <RevealText text={text} reveal={reveal} rerun={rerun} mono={mono} />
  if (c.state === 'absent') {
    return (
      <Hint text={c.why || 'Not in this core.'}>
        <span tabIndex={0} className="cursor-help italic text-muted underline decoration-dotted underline-offset-2">
          <span aria-hidden="true">{MARK.absent.glyph} </span>absent
          {c.why && <span className="sr-only">: {c.why}</span>}
        </span>
      </Hint>
    )
  }
  if (c.state === 'inferred') {
    return (
      <Hint text={c.why || 'Worked out, not read from a field.'}>
        <span tabIndex={0} className="cursor-help">
          <span className={mono ? 'font-mono' : ''}>{text}</span>{' '}
          <span className="whitespace-nowrap rounded border border-dashed px-1 text-[10px] text-muted">
            <span aria-hidden="true">{MARK.inferred.glyph} </span>inferred
          </span>
          {c.why && <span className="sr-only">: {c.why}</span>}
        </span>
      </Hint>
    )
  }
  if (c.why) {
    return <Hint text={c.why}><span tabIndex={0} className={`cursor-help ${mono ? 'font-mono' : ''}`}>{text || '—'}</span></Hint>
  }
  return <span className={mono ? 'font-mono' : ''}>{text || '—'}</span>
}

// KindChip names a wait kind. The word is always there; the tint only helps find it.
export function KindChip({ kind }) {
  const tone = KIND_TONE[kind] || 'muted'
  return <span className="whitespace-nowrap"><Badge tone={tone === 'info' ? 'accent' : tone}>{kind || 'running'}</Badge></span>
}

export function CopyButton({ text, label = 'Copy', title }) {
  const [done, setDone] = useState(false)
  const copy = async () => {
    try { await navigator.clipboard.writeText(typeof text === 'function' ? text() : text) } catch { /* the text is on screen */ }
    setDone(true)
    setTimeout(() => setDone(false), 1500)
  }
  return (
    <button type="button" onClick={copy} title={title}
      className="inline-flex shrink-0 items-center gap-1 rounded px-1.5 py-0.5 text-[11px] text-muted transition hover:bg-surface2 hover:text-fg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary/40">
      {done ? <Icon.Check size={13} /> : <Icon.Copy size={13} />}
      <span aria-live="polite">{done ? 'Copied' : label}</span>
    </button>
  )
}

// ReaderPill: a reader's state as a pill (glyph + word, tone as a help).
export function ReaderPill({ reader }) {
  const st = readerState(reader)
  return <StatusPill tone={st.tone} label={st.text} title={st.text} />
}

// ---------------------------------------------------------------- sections

// GenericSection draws one section of an envelope. ctx carries what a row can open: a thread's
// stack (by LWP) or a session, and which session is selected.
export function GenericSection({ section, ctx = {} }) {
  if (!section) return null
  if (section.kind === 'text') {
    return <pre className="whitespace-pre-wrap break-words rounded-lg bg-surface2 p-2.5 font-mono text-[11px] leading-relaxed text-fg"><RevealText text={section.text} reveal={ctx.reveal} rerun={ctx.rerun} /></pre>
  }
  if (section.kind === 'kv') {
    return (
      <dl className="grid grid-cols-[minmax(8rem,max-content)_minmax(0,1fr)] gap-x-4 gap-y-1.5 text-xs">
        {(section.items || []).map((it, i) => (
          <Fragment key={`${it.label}-${i}`}>
            <dt className="text-muted">{it.label}</dt>
            <dd className="min-w-0 break-words text-fg"><Marked cell={{ value: it.value, state: it.state, why: it.why }} mono={it.mono} reveal={ctx.reveal} rerun={ctx.rerun} /></dd>
          </Fragment>
        ))}
      </dl>
    )
  }
  if (section.kind === 'table') return <SectionTable section={section} ctx={ctx} />
  return <pre className="overflow-x-auto rounded-lg bg-surface2 p-2.5 font-mono text-[11px]">{JSON.stringify(section, null, 2)}</pre>
}

// runCard: the Query Runner card a session row belongs to (by its id or pid), or ''.
export function runCard(ctx, r) {
  const m = ctx?.runConns
  if (!m) return ''
  for (const k of ['id', 'pid', 'session']) {
    const v = cellOf(r[k]).value
    if (v != null && v !== '' && m[String(v)]) return m[String(v)]
  }
  return ''
}

// SectionTable: a table whose rows open. A row's fields beyond the columns (a session's
// transaction, what it holds, its connection) are its detail; a row with an lwp opens its stack.
function SectionTable({ section, ctx }) {
  const cols = section.columns || []
  const rows = section.rows || []
  const shown = new Set(cols.map((c) => c.key))
  const extraOf = (r) => Object.keys(r).filter((k) => !shown.has(k) && !k.startsWith('_') && k !== 'lwp' && k !== 'thread')
  const sel = ctx.selected != null ? String(ctx.selected) : null
  const [open, setOpen] = useState(() => new Set())
  useEffect(() => {
    if (sel == null) return
    const i = rows.findIndex((r) => String(cellOf(r.id).value) === sel)
    if (i >= 0) setOpen((p) => new Set(p).add(i))
  }, [sel]) // eslint-disable-line react-hooks/exhaustive-deps
  const toggle = (i) => setOpen((p) => { const n = new Set(p); if (n.has(i)) n.delete(i); else n.add(i); return n })
  const opens = rows.some((r) => extraOf(r).length > 0 || r.lwp)
  if (rows.length === 0) return <p className="text-xs text-muted">Nothing of this kind in the core.</p>
  return (
    <div className="overflow-x-auto">
      {/* named by aria-label, not a caption: the heading above already shows the title, and a
          caption's text is read out (and copied) a second time (PXC re-test: titles twice) */}
      <table className="w-full border-collapse text-xs" aria-label={section.title || undefined}>
        <thead>
          <tr className="border-b text-left text-[11px] text-muted">
            {opens && <th scope="col" className="w-6 py-1.5"><span className="sr-only">Open</span></th>}
            {cols.map((c) => <th key={c.key} scope="col" className="whitespace-nowrap px-2 py-1.5 font-medium">{c.label}</th>)}
          </tr>
        </thead>
        <tbody>
          {rows.map((r, i) => {
            const extra = extraOf(r)
            const isOpen = open.has(i)
            const isSel = sel != null && String(cellOf(r.id).value) === sel
            const canOpen = extra.length > 0 || r.lwp
            return (
              <Fragment key={i}>
                <tr className={`border-b align-top last:border-0 ${isSel ? 'bg-primary/10' : ''}`}>
                  {opens && (
                    <td className="py-1.5">
                      {canOpen && (
                        <button type="button" aria-expanded={isOpen} onClick={() => toggle(i)}
                          aria-label={`${isOpen ? 'Close' : 'Open'} row ${show(cellOf(r[cols[0]?.key]).value) || i + 1}`}
                          className="rounded p-0.5 text-muted hover:bg-surface2 hover:text-fg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary/40">
                          <Icon.Chevron size={12} className={`transition-transform ${isOpen ? '' : '-rotate-90'}`} />
                        </button>
                      )}
                    </td>
                  )}
                  {cols.map((c, ci) => (
                    <td key={c.key} className={`px-2 py-1.5 ${c.mono ? 'font-mono' : ''} max-w-[28rem] break-words`}>
                      {c.key === 'wait' && cellOf(r[c.key]).value ? <KindChip kind={cellOf(r[c.key]).value} /> : <Marked cell={r[c.key]} mono={c.mono} reveal={ctx.reveal} rerun={ctx.rerun} />}
                      {ci === 0 && runCard(ctx, r) && (
                        <span className="ml-1.5 whitespace-nowrap rounded-full bg-primary/15 px-1.5 py-px text-[10.5px] font-medium text-primary"
                          title="A session of the Query Runner run that took this core">{`run card: ${runCard(ctx, r)}`}</span>
                      )}
                    </td>
                  ))}
                </tr>
                {isOpen && (
                  <tr className="border-b bg-surface2/40">
                    <td />
                    <td colSpan={cols.length} className="px-2 py-2">
                      {extra.length > 0 && (
                        <dl className="grid grid-cols-[minmax(7rem,max-content)_minmax(0,1fr)] gap-x-4 gap-y-1">
                          {extra.map((k) => (
                            <Fragment key={k}>
                              <dt className="text-muted">{k}</dt>
                              <dd className="min-w-0 break-words"><Marked cell={r[k]} reveal={ctx.reveal} rerun={ctx.rerun} /></dd>
                            </Fragment>
                          ))}
                        </dl>
                      )}
                      {r.lwp && ctx.onThread && (
                        <Button size="sm" variant="subtle" className="mt-2" onClick={() => ctx.onThread(r.lwp)}>
                          <Icon.Nodes size={13} /> Its stack (LWP {r.lwp})
                        </Button>
                      )}
                    </td>
                  </tr>
                )}
              </Fragment>
            )
          })}
        </tbody>
      </table>
    </div>
  )
}

// ---------------------------------------------------------------- by hand

// ByHandDrawer: the command for this core and the stand-alone script, fetched when opened.
export function ByHandDrawer({ reader, api, binary, core }) {
  const [script, setScript] = useState(null)
  const [err, setErr] = useState('')
  useEffect(() => {
    let live = true
    setScript(null); setErr('')
    api?.script(reader.id).then((s) => { if (live) setScript(s || '') }).catch((e) => { if (live) setErr(e.message) })
    return () => { live = false }
  }, [reader.id, api])
  const cmd = gdbCommand(reader.id, { binary, core, engine: reader.engine, needs: reader.needs, typeDonor: reader.typeDonor, debugDir: reader.debugDir })
  const verified = reader.versions?.verified || []
  const readOn = reader.versions?.read || []
  return (
    <div className="space-y-2 rounded-lg border bg-surface2/40 p-3 text-xs">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-muted">
        <span>needs: <span className="text-fg">{NEEDS_TEXT[reader.needs] || reader.needs}</span></span>
        {reader.cost && <span>cost: <span className="text-fg">{COST_TEXT[reader.cost] || reader.cost}</span></span>}
        <span>{verified.length ? <>checked on a real core: <span className="text-fg">{verified.join(', ')}</span></>
          : readOn.length ? <>read on <span className="text-fg">{readOn.join(', ')}</span> (the structures of those versions; not yet checked against a live server)</>
            : 'written from the source, not yet run on a real core'}</span>
        {verified.length > 0 && readOn.length > 0 && <span>read on <span className="text-fg">{readOn.join(', ')}</span> (the structures of those versions)</span>}
      </div>
      <div>
        <div className="mb-1 flex items-center gap-2">
          <span className="font-medium text-fg">On any machine with gdb, the same build and its debug packages</span>
          <span className="ml-auto"><CopyButton text={cmd} label="Copy the command" /></span>
        </div>
        <pre className="overflow-x-auto rounded bg-surface2 p-2 font-mono text-[11px] leading-relaxed">{cmd}</pre>
      </div>
      <div>
        <div className="mb-1 flex flex-wrap items-center gap-2">
          <span className="font-mono text-fg">{scriptFile(reader.id)}</span>
          <span className="text-muted">stands alone, no DBCanvas needed</span>
          <span className="ml-auto flex items-center gap-1">
            {script && <CopyButton text={script} label="Copy the script" />}
            <a href={scriptUrl(reader.id)} download={scriptFile(reader.id)}
              className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] text-muted hover:bg-surface2 hover:text-fg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary/40">
              <Icon.Package size={13} /> Download
            </a>
          </span>
        </div>
        {err ? <p className="text-danger">The script could not be fetched: {err}</p>
          : script === null ? <p className="text-muted" role="status">Fetching the script…</p>
            : <pre className="max-h-72 overflow-auto rounded bg-surface2 p-2 font-mono text-[11px] leading-relaxed">{script}</pre>}
      </div>
    </div>
  )
}

// ---------------------------------------------------------------- one reader's block

// ReaderBlock is a reader on a tab: its title and state, run / re-run, copy as text, by hand,
// and its sections. `focus` scrolls to it and moves the keyboard there (an evidence link).
// `target` ({ section, reached }) is an investigation's link to this reader: once the place is
// on screen (the one section when it has one and the result is in, else the block) it is
// scrolled to and lit, and onReached says so.
export function ReaderBlock({ reader, env, error, ctx, onRun, focus, target, onReached }) {
  const [hand, setHand] = useState(false)
  const head = useRef(null)
  const secRefs = useRef([])
  useEffect(() => {
    if (!focus || !head.current) return
    head.current.scrollIntoView?.({ block: 'start', behavior: 'smooth' })
    head.current.focus?.({ preventScroll: true })
  }, [focus])
  const st = readerState(reader)
  const sections = env?.sections || []
  // the section the link names, when this result has it
  const litSec = target && target.section != null && target.section < sections.length ? target.section : -1
  // the result has come in, or will not (not run, failed, off): the place is as found as it gets
  const settled = !!env || !!error || reader.state !== 'done'
  useEffect(() => {
    if (!target || target.reached || !settled) return
    const el = (litSec >= 0 && secRefs.current[litSec]) || head.current
    if (!el) return
    el.scrollIntoView?.({ block: 'start', behavior: 'smooth' })
    head.current?.focus?.({ preventScroll: true })
    onReached?.()
  }, [target?.n, target?.reached, settled, litSec]) // eslint-disable-line react-hooks/exhaustive-deps
  const litBlock = !!target?.reached && litSec < 0
  const asText = () => sections.map(sectionAsText).join('\n\n')
  // Reveal for this reader's masked values (an admin's, audited; corereaders_secrets.go); a mask
  // with no value kept here offers to run just this reader again (its new result names refs)
  const rerun = !reader.applies ? null : onRun ? () => onRun(reader.id)
    : ctx.coreApi?.run && ctx.coreId ? () => ctx.coreApi.run(ctx.coreId, reader.id) : null
  const rctx = ctx.coreApi?.reveal && ctx.coreId
    ? { ...ctx, reveal: (ref) => ctx.coreApi.reveal(ctx.coreId, reader.id, ref), rerun } : ctx
  const id = `core-reader-${reader.id}`
  return (
    <section id={id} aria-labelledby={`${id}-h`} data-linked={target ? (litSec >= 0 ? `section-${litSec}` : 'reader') : undefined}
      className={`ui-card rounded-xl border bg-surface ${focus || litBlock ? 'ring-2 ring-primary/40' : ''}`}>
      <div className="ui-card-head flex flex-wrap items-center gap-2 border-b px-4 py-2.5">
        <h3 id={`${id}-h`} ref={head} tabIndex={-1} className="text-sm font-semibold text-fg focus:outline-none">
          {sections.length === 1 && sections[0].title ? sections[0].title : reader.title}
        </h3>
        <span className="font-mono text-[11px] text-muted">{reader.id}</span>
        <StatusPill tone={st.tone} label={st.text} />
        <span className="ml-auto flex flex-wrap items-center gap-1">
          {sections.length > 0 && <CopyButton text={asText} label="Copy as text" />}
          {sections.length > 0 && ctx.coreApi?.toCase && ctx.coreId && (
            <SendToCase api={ctx.coreApi} coreId={ctx.coreId} node={ctx.node} what={{ sections: [{ reader: reader.id }] }} variant="ghost" />
          )}
          {reader.applies && onRun && (
            <Button size="sm" variant="ghost" onClick={() => onRun(reader.id)} disabled={reader.state === 'running' || reader.state === 'queued'}
              why="Already reading">
              <Icon.Play size={12} /> {reader.state === 'done' || reader.state === 'failed' ? 'Run again' : 'Run'}
            </Button>
          )}
          <Button size="sm" variant={hand ? 'subtle' : 'ghost'} aria-expanded={hand} aria-controls={`${id}-hand`} onClick={() => setHand((v) => !v)}>
            <Icon.Terminal size={12} /> By hand
          </Button>
        </span>
      </div>
      <div className="space-y-3 p-4">
        {hand && <div id={`${id}-hand`}><ByHandDrawer reader={reader} api={ctx.api} binary={ctx.binary} core={ctx.coreName} /></div>}
        {error && <p className="text-xs text-danger">The result could not be read: {error}</p>}
        {!env && !error && (reader.state === 'done'
          ? <p className="text-xs text-muted" role="status">Fetching the result…</p>
          : <p className="text-xs text-muted">{!reader.applies ? st.text : reader.state === 'failed' || reader.state === 'off' ? `${st.text[0].toUpperCase()}${st.text.slice(1)}.` : `Not read yet: ${st.text}.`}</p>)}
        {env && (reader.state === 'failed' || reader.state === 'off') && sections.length > 0 && (
          <p className="text-xs text-muted">What it read before it stopped:</p>
        )}
        {sections.map((s, i) => (
          <div key={i} id={`${id}-s${i}`} ref={(el) => { secRefs.current[i] = el }}
            className={`space-y-1.5 ${litSec === i && target?.reached ? '-m-1.5 rounded-lg p-1.5 ring-2 ring-primary/40' : ''}`}>
            {sections.length > 1 && (s.title || (ctx.coreApi?.toCase && ctx.coreId)) && (
              <div className="flex items-center gap-2">
                {s.title && <h4 className="text-xs font-semibold text-fg">{s.title}</h4>}
                {ctx.coreApi?.toCase && ctx.coreId && (
                  <span className="ml-auto">
                    <SendToCase api={ctx.coreApi} coreId={ctx.coreId} node={ctx.node} what={{ sections: [{ reader: reader.id, section: i }] }}
                      label="Send this section" variant="ghost" />
                  </span>
                )}
              </div>
            )}
            <GenericSection section={s} ctx={rctx} />
          </div>
        ))}
        {env?.errors?.length > 0 && (
          <div className="text-xs">
            <Badge tone="warning">partial</Badge>
            <ul className="mt-1 list-disc space-y-0.5 pl-5 text-muted">{env.errors.map((e, i) => <li key={i} className="font-mono text-[11px]">{e}</li>)}</ul>
          </div>
        )}
        {env?.notes?.length > 0 && <ul className="space-y-0.5 text-[11px] text-muted">{env.notes.map((n, i) => <li key={i}>{n}</li>)}</ul>}
      </div>
    </section>
  )
}
