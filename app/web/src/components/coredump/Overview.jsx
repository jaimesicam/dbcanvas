// Overview.jsx — the first tab of a core (spec 9.1; mockup board "What was happening"): the
// verdict paragraph whose clauses link to their evidence, the time strip, the tiles, the roots
// of the wait graph, every reader with its state, and what was collected beside the core.

import { Icon } from '../Icons.jsx'
import { Button } from '../ui.jsx'
import { sendHandoff, nudgeHandoff } from '../../lib/handoff.js'
import { StatusPill } from '../StatusPill.jsx'
import { ReaderPill } from './Sections.jsx'
import { WaitTree } from './Waits.jsx'
import { classLabel, CLASS_TONE, CLASS_LABEL, timeStrip, bothWays, clock, coreNow, readerState, busyReaders } from '../../lib/coreModel.js'

const TILE_TONE = {
  danger: 'text-[color:var(--status-crit)]', warning: 'text-[color:var(--status-warn)]', success: 'text-[color:var(--status-ok)]',
}

// VerdictCard: the class chip (and what the old analyzer said, when it differs), then the
// paragraph. A clause with evidence is a link to that reader's section.
export function VerdictCard({ verdict, readers, onEvidence, error }) {
  if (error) return <div className="rounded-xl border px-4 py-3 text-xs text-danger">The verdict could not be read: {error}</div>
  if (!verdict) {
    return (
      <div className="rounded-xl border bg-surface px-4 py-3 text-xs text-muted" role="status">
        {busyReaders(readers) ? 'The verdict is built from the readers that have run; it grows as more finish.' : 'No verdict yet: run the readers.'}
      </div>
    )
  }
  const tone = CLASS_TONE[verdict.class] || 'muted'
  const box = tone === 'danger' ? 'border-danger/40 bg-danger/5' : tone === 'warning' ? 'border-warning/40 bg-warning/5' : 'bg-surface'
  const evidence = [...new Set((verdict.paragraph || []).map((c) => c.evidence).filter(Boolean))]
  return (
    <section aria-label="Verdict" className={`ui-card rounded-xl border px-4 py-3 ${box}`}>
      <div className="mb-2 flex flex-wrap items-center gap-2">
        <StatusPill tone={tone} label={classLabel(verdict.class)} />
        {verdict.previous && verdict.previous !== verdict.class && (
          <span className="text-[11px] text-muted">the stack alone says “{CLASS_LABEL[verdict.previous] || verdict.previous}”</span>
        )}
        {busyReaders(readers) && <span className="text-[11px] text-muted" role="status">more readers are running; this grows as they finish</span>}
      </div>
      <p className="text-sm leading-relaxed text-fg">
        {(verdict.paragraph || []).map((c, i) => (
          <span key={i}>
            {c.evidence && onEvidence ? (
              <button type="button" onClick={() => onEvidence(c.evidence)}
                title={`Evidence: ${c.evidence}`}
                className="text-left underline decoration-dotted decoration-1 underline-offset-[3px] hover:text-primary hover:decoration-solid focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary/40">
                {c.text}
              </button>
            ) : c.text}
            {i < verdict.paragraph.length - 1 ? ' ' : ''}
          </span>
        ))}
      </p>
      {evidence.length > 0 && (
        <div className="mt-2 flex flex-wrap items-center gap-x-2 gap-y-1 text-[11px] text-muted">
          <span>Evidence:</span>
          {evidence.map((rid, i) => {
            return (
              <span key={rid}>
                <button type="button" onClick={() => onEvidence?.(rid)} className="font-mono text-primary hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary/40">
                  {rid}
                </button>
                {i < evidence.length - 1 && <span aria-hidden="true"> · </span>}
              </span>
            )
          })}
        </div>
      )}
    </section>
  )
}

// TimeStrip: a core has no clock (spec 7). The range the contents are from, when the file was
// written, and the events the readers dated, each shown both ways.
export function TimeStrip({ time, onEvidence }) {
  const { marks, span } = timeStrip(time)
  const now = coreNow(time)
  if (!span) return null
  return (
    <section aria-label="Time" className="ui-card rounded-xl border bg-surface px-4 py-3">
      <div className="mb-2 flex flex-wrap items-baseline gap-x-3 gap-y-1">
        <h3 className="text-sm font-semibold text-fg">Time</h3>
        <span className="text-xs text-muted">
          A core has no clock.
          {time.now_lower && <> Its contents are from about <b className="text-fg">{clock(time.now_lower)}</b>.</>}
          {time.now_upper && time.now_upper !== time.now_lower && <> It was taken by <b className="text-fg">{clock(time.now_upper)}</b> at the latest.</>}
        </span>
      </div>
      <div className="relative mx-2 my-3 h-1.5 rounded-full bg-surface2" role="img"
        aria-label={`From ${clock(span.from)} to ${clock(span.to)}, ${marks.length} marks, listed below`}>
        {time.now_lower && time.now_upper && (
          <span className="absolute inset-y-0 rounded-full bg-warning/50"
            style={{ left: `${pos(marks, time.now_lower) * 100}%`, right: `${(1 - pos(marks, time.now_upper)) * 100}%` }} />
        )}
        {marks.map((m, i) => (
          <span key={i} aria-hidden="true" className={`absolute top-1/2 h-3 w-0.5 -translate-y-1/2 ${m.kind === 'event' ? 'bg-muted' : 'bg-fg'}`}
            style={{ left: `${m.at * 100}%` }} />
        ))}
      </div>
      <ol className="grid gap-x-6 gap-y-1.5 text-xs lg:grid-cols-2">
        {marks.map((m, i) => (
          <li key={i} className="grid min-w-0 grid-cols-[minmax(5.5rem,max-content)_minmax(0,1fr)] gap-x-2">
            <span className="font-mono text-muted">{bothWays(m.ts, now)}</span>
            <span className="min-w-0 break-words">
              {m.evidence && onEvidence ? (
                <button type="button" onClick={() => onEvidence(m.evidence)} className="text-left text-fg underline decoration-dotted hover:text-primary">{m.label}</button>
              ) : <span className="text-fg">{m.label}</span>}
              {m.newest && <span className="ml-1 text-[10px] text-muted">(newest in the core)</span>}
              {m.latest && <span className="ml-1 text-[10px] text-muted">(at the latest)</span>}
              {m.aside && <span className="ml-1 text-[10px] text-muted">(worked out, and set aside: a clock read in the core contradicts it)</span>}
            </span>
          </li>
        ))}
      </ol>
    </section>
  )
}

const pos = (marks, ts) => marks.find((m) => m.ts === ts)?.at ?? 0

export function Tiles({ tiles, onEvidence }) {
  if (!tiles?.length) return null
  return (
    <div className="grid grid-cols-2 gap-3 md:grid-cols-3 xl:grid-cols-6">
      {tiles.map((t, i) => {
        const body = (
          <>
            <div className="text-[11px] uppercase tracking-wide text-muted">{t.label}</div>
            <div className={`truncate font-mono text-sm font-semibold ${TILE_TONE[t.tone] || 'text-fg'}`}>
              {t.value || '—'}
              {(t.tone === 'danger' || t.tone === 'warning') && <span className="sr-only"> ({t.tone === 'danger' ? 'bad' : 'worth a look'})</span>}
            </div>
            {t.sub && <div className="text-[11px] leading-snug text-muted">{t.sub}</div>}
          </>
        )
        return t.evidence && onEvidence ? (
          <button key={i} type="button" onClick={() => onEvidence(t.evidence)} title={`Evidence: ${t.evidence}`}
            className="rounded-xl border bg-surface px-3 py-2 text-left transition hover:border-primary/50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary/40">
            {body}
          </button>
        ) : <div key={i} className="rounded-xl border bg-surface px-3 py-2">{body}</div>
      })}
    </div>
  )
}

// ReadersList: every reader of this core, one row each, with its state and run / by hand.
export function ReadersList({ readers, onRun, onReadAll, onByHand, onEvidence, error }) {
  const list = readers || []
  const left = list.filter((r) => r.applies && r.state !== 'done' && r.state !== 'running' && r.state !== 'queued').length
  return (
    <section id="core-readers" aria-label="Readers" className="ui-card rounded-xl border bg-surface">
      <div className="ui-card-head flex flex-wrap items-center gap-2 border-b px-4 py-2.5">
        <h3 className="text-sm font-semibold text-fg">Readers</h3>
        <span className="text-[11px] text-muted">one question, one script</span>
        <Button size="sm" variant="outline" className="ml-auto" onClick={onReadAll} disabled={left === 0}
          why="Every reader that applies has run or is running">
          <Icon.Play size={12} /> Read everything
        </Button>
      </div>
      {error && <p className="px-4 py-2 text-xs text-danger">{error}</p>}
      <ul className="divide-y">
        {list.map((r) => {
          const st = readerState(r)
          return (
            <li key={r.id} className="flex flex-wrap items-center gap-x-2 gap-y-1 px-4 py-1.5 text-xs">
              <span aria-hidden="true" className="w-3 text-center font-mono text-muted">{st.glyph}</span>
              {r.state === 'done' && onEvidence ? (
                <button type="button" onClick={() => onEvidence(r.id)} className="font-mono text-fg underline decoration-dotted hover:text-primary">{r.id}</button>
              ) : <span className="font-mono text-fg">{r.id}</span>}
              <span className="sr-only">: {st.word}.</span>
              <span className="min-w-0 flex-1 truncate text-muted" title={r.summary || st.text}>
                {r.state === 'done' && r.summary ? r.summary : st.text}
              </span>
              {r.state === 'done' && r.tookMs != null && <span className="font-mono text-[10px] text-muted">{(r.tookMs / 1000).toFixed(1)} s</span>}
              {r.applies && r.state !== 'done' && r.state !== 'running' && r.state !== 'queued' && onRun && (
                <button type="button" onClick={() => onRun(r.id)} aria-label={`Run ${r.id}`}
                  className="rounded px-1.5 py-0.5 text-[11px] text-primary hover:bg-surface2 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary/40">run</button>
              )}
              {onByHand && (
                <button type="button" onClick={() => onByHand(r.id)} aria-label={`${r.id} by hand`}
                  className="rounded px-1.5 py-0.5 text-[11px] text-muted hover:bg-surface2 hover:text-fg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary/40">by hand</button>
              )}
              {r.state !== 'done' && <ReaderPillHidden reader={r} />}
            </li>
          )
        })}
      </ul>
    </section>
  )
}

// The row already says the state in words; the pill is only kept for a failure, which deserves
// the icon as well.
function ReaderPillHidden({ reader }) {
  return reader.state === 'failed' ? <ReaderPill reader={reader} /> : null
}

export function BesideCore({ items }) {
  if (!items?.length) return null
  return (
    <section aria-label="Beside the core" className="ui-card rounded-xl border bg-surface">
      <div className="ui-card-head border-b px-4 py-2.5"><h3 className="text-sm font-semibold text-fg">Beside the core</h3></div>
      <dl className="grid grid-cols-[minmax(6rem,max-content)_minmax(0,1fr)] gap-x-4 gap-y-1.5 px-4 py-3 text-xs">
        {items.map((it, i) => (
          <div key={i} className="contents">
            <dt className="text-muted">{it.label}</dt>
            <dd className="text-fg">{it.text}</dd>
          </div>
        ))}
      </dl>
    </section>
  )
}

// TakenBy: the Query Runner run that took this core (verdict.takenBy, coreqrlink.go), with its
// cards' connection ids, which are the sessions to look for in this core.
export function TakenBy({ link }) {
  if (link?.source === 'packets' || link?.source === 'crash') return <TakenAt link={link} />
  if (!link?.runId) return null
  const cards = (link.cards || []).filter((c) => (c.conns || []).length)
  return (
    <section aria-label="Taken by a Query Runner run" className="ui-card rounded-xl border border-primary/30 bg-primary/5 px-4 py-2.5 text-xs">
      <p className="text-fg">{link.text || `Taken by Query Runner run ${link.runId}`}.</p>
      {cards.length > 0 && (
        <ul aria-label="The run's sessions in this core" className="mt-1 space-y-0.5">
          {cards.map((c) => (
            <li key={c.id} className="text-muted">
              <span className="font-medium text-fg">{c.label || c.id}</span>{` (conn ${c.conns.join(', ')})${(c.seen || []).length ? `: ${c.seen.join('; ')}` : ''}`}
            </li>
          ))}
        </ul>
      )}
      {(link.expect || []).length > 0 && (
        <div className="mt-2">
          <h4 className="text-[11px] font-semibold uppercase tracking-wide text-muted">The run expected</h4>
          <table className="mt-1 w-full border-collapse text-xs" aria-label="The run's expectations and what the core shows">
            <thead>
              <tr className="border-b text-left text-[11px] text-muted">
                <th scope="col" className="py-1 pr-3 font-medium">Expectation</th>
                <th scope="col" className="py-1 pr-3 font-medium">The run saw</th>
                <th scope="col" className="py-1 font-medium">The core shows</th>
              </tr>
            </thead>
            <tbody>
              {link.expect.map((e, i) => (
                <tr key={i} className="border-b align-top last:border-0">
                  <td className="py-1 pr-3 font-mono text-fg">{e.line}{e.note ? <span className="block font-sans text-[11px] text-muted">{e.note}</span> : null}</td>
                  <td className="py-1 pr-3">
                    {e.pass == null ? <span className="text-muted">not checked yet (checked when the run ends)</span>
                      : <StatusPill tone={e.pass ? 'success' : 'danger'} label={`${e.pass ? 'met' : 'not met'}: ${e.seen}`} />}
                  </td>
                  <td className="py-1 text-fg">{(e.core || []).length ? e.core.join('; ') : <span className="text-muted">nothing of its sessions in the wait graph</span>}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  )
}

// TakenAt: a core taken at a Packets flight recorder's hit (pktcore.go), with the capture to open,
// or a crash the armed watch caught (corearm.go).
export function TakenAt({ link }) {
  const packets = link.source === 'packets'
  const open = () => { sendHandoff('pkt.open', link.captureId); location.hash = 'diagnose/packets'; nudgeHandoff() }
  return (
    <section aria-label={packets ? 'Taken at a Packets hit' : 'Caught after a crash'}
      className={`ui-card flex flex-wrap items-center gap-2 rounded-xl border px-4 py-2.5 text-xs ${packets ? 'border-primary/30 bg-primary/5' : 'border-danger/30 bg-danger/5'}`}>
      <p className="min-w-0 flex-1 text-fg">{link.text}.</p>
      {packets && link.captureId && <Button size="sm" variant="outline" onClick={open}>Open the capture</Button>}
    </section>
  )
}

// Overview puts them together, as the mockup's board does.
export function Overview({ verdict, verdictErr, waits, readers, readersErr, onEvidence, onRun, onReadAll, onByHand, onOpen, onWaits, extra }) {
  const now = coreNow(verdict?.time)
  return (
    <div className="space-y-3">
      <VerdictCard verdict={verdict} readers={readers} onEvidence={onEvidence} error={verdictErr} />
      <TakenBy link={verdict?.takenBy} />
      <TimeStrip time={verdict?.time} onEvidence={onEvidence} />
      <Tiles tiles={verdict?.tiles} onEvidence={onEvidence} />
      <div className="grid gap-3 xl:grid-cols-[minmax(0,1fr)_22rem]">
        <section aria-label="Who waits on whom" className="ui-card min-w-0 rounded-xl border bg-surface">
          <div className="ui-card-head flex flex-wrap items-center gap-2 border-b px-4 py-2.5">
            <h3 className="text-sm font-semibold text-fg">Who waits on whom</h3>
            <span className="text-[11px] text-muted">
              {waits?.roots?.length ? `${waits.roots.length} root${waits.roots.length === 1 ? '' : 's'}. ` : ''}Rows under a row wait for it.
            </span>
            {onWaits && <Button size="sm" variant="ghost" className="ml-auto" onClick={onWaits}>Open Waits <Icon.Arrow size={12} /></Button>}
          </div>
          <div className="p-4">
            <WaitTree graph={waits} now={now} onOpen={onOpen} compact maxRows={14} />
          </div>
        </section>
        <aside className="space-y-3">
          <ReadersList readers={readers} onRun={onRun} onReadAll={onReadAll} onByHand={onByHand} onEvidence={onEvidence} error={readersErr} />
          <BesideCore items={verdict?.beside} />
        </aside>
      </div>
      {extra}
    </div>
  )
}

