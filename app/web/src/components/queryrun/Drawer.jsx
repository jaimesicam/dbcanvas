import { useEffect, useState } from 'react'
import { queryrunApi } from '../../lib/queryrunApi.js'
import { fmtS, fmtMs, fmtN, sumSeconds, clip, STATE_WORD } from './model.js'

// Query Runner — the drawer under the charts: what is selected, in full. A segment shows its
// statements; an error tick its class, count by second and the statements that failed; a
// range its totals. "Expect this" turns a figure into an expectation line.

export function Drawer({ runId, sel, cards, views, onClose, onExpect, height = 200, onExplore }) {
  const [stmts, setStmts] = useState(null)
  const [err, setErr] = useState('')
  const card = sel?.card ? cards.find((c) => c.id === sel.card) : null
  const view = sel?.card ? views?.[sel.card] : null
  useEffect(() => {
    setStmts(null)
    setErr('')
    if (!sel?.card) return
    let from = 0
    let to = 0
    let cls = ''
    if (sel.kind === 'segment') { from = sel.seg.a; to = sel.seg.b }
    else if (sel.kind === 'error' || sel.kind === 'second') { from = sel.t * 1000; to = (sel.t + 1) * 1000 }
    else return
    if (sel.kind === 'error') cls = sel.cls || ''
    let off = false
    // A saved run carries its statement log; a run in memory is asked for it.
    const kept = views?.[sel.card]?.statements
    const read = kept ? Promise.resolve(kept.filter((s) => s.end >= from && s.start <= to && (!cls || s.class === cls)))
      : runId ? queryrunApi.statements(runId, { card: sel.card, from, to, cls }) : Promise.resolve([])
    read.then((l) => {
      if (off) return
      let list = Array.isArray(l) ? l : []
      if (sel.kind === 'segment') list = list.filter((s) => s.session === sel.session || sel.seg.s === 'waiting')
      if (sel.kind === 'error') list = list.filter((s) => s.outcome === 'error')
      setStmts(list)
    }).catch((e) => { if (!off) setErr(e.message) })
    return () => { off = true }
  }, [runId, sel?.kind, sel?.card, sel?.session, sel?.t, sel?.seg?.a, sel?.cls])
  if (!sel) {
    return (
      <div className="flex h-8 items-center justify-between border-t px-3 text-[11px] text-muted">
        <span>Click a segment, an error tick or a second to see its statements. Shift-drag across the lanes or the charts to select a range.</span>
        <span>← → move one second · Shift jumps to events</span>
      </div>
    )
  }
  const label = card?.label || sel.card
  let title = ''
  let body = null
  let expect = null
  if (sel.kind === 'segment') {
    const dur = sel.seg.b - sel.seg.a
    title = `${label} · session ${sel.session}${view?.serverIds?.[sel.session - 1] ? ` (id ${view.serverIds[sel.session - 1]})` : ''} · ${STATE_WORD[sel.seg.s] || sel.seg.s}, ${fmtS(sel.seg.a / 1000)} to ${fmtS(sel.seg.b / 1000)} (${fmtMs(dur)})`
    if (sel.seg.why) body = <p className="mb-1 text-xs">{sel.seg.why}</p>
    if (['waiting', 'gated'].includes(sel.seg.s) && dur > 200) expect = { card: label, waitedMs: { gt: Math.floor(dur * 0.8) }, note: `${label} waits (${STATE_WORD[sel.seg.s]})` }
  } else if (sel.kind === 'error') {
    const classes = view?.errors || []
    const sec = (view?.seconds || []).find((s) => s.t === sel.t)
    title = `${label} · errors at ${sel.t}–${sel.t + 1} s`
    body = (
      <div className="mb-2 space-y-1">
        {classes.map((c) => (
          <div key={c.class} className="rounded border bg-bg p-2 text-xs">
            <div className="flex flex-wrap items-baseline gap-x-3">
              <span className="font-semibold text-danger">{c.class}{c.code ? ` ${c.code}` : ''}</span>
              <span>{fmtN(c.count)} in the run{sec?.errors?.[c.class] ? ` · ${fmtN(sec.errors[c.class])} in this second` : ''}</span>
              <span className="text-muted">first {fmtS(c.firstMs / 1000)} · last {fmtS(c.lastMs / 1000)}</span>
              <button type="button" className="ml-auto text-primary hover:underline" onClick={() => onExpect?.({ card: label, errors: { class: c.class, gt: 0 }, note: `${c.class} errors happen` })}>Expect this</button>
            </div>
            <ErrorSparkline secs={view?.seconds || []} cls={c.class} />
            <p className="mt-1 break-words font-mono text-[11px]">{c.message}</p>
            {c.sql && <p className="mt-0.5 truncate font-mono text-[11px] text-muted">{c.sql}</p>}
          </div>
        ))}
      </div>
    )
  } else if (sel.kind === 'second' || sel.kind === 'range') {
    const from = sel.kind === 'range' ? Math.floor(sel.from) : sel.t
    const to = sel.kind === 'range' ? Math.ceil(sel.to) - 1 : sel.t
    title = sel.kind === 'range' ? `Range ${fmtS(sel.from)} to ${fmtS(sel.to)}` : `${sel.t}–${sel.t + 1} s`
    body = (
      <table className="w-full text-xs">
        <thead><tr className="border-b text-left text-muted">
          <th scope="col" className="py-1 pr-3">Card</th><th scope="col" className="pr-3 text-right">Started</th><th scope="col" className="pr-3 text-right">Completed</th>
          <th scope="col" className="pr-3 text-right">Failed</th><th scope="col" className="pr-3 text-right">Cut</th><th scope="col" className="pr-3 text-right">p50</th>
          <th scope="col" className="pr-3 text-right">p95</th><th scope="col" className="pr-3 text-right">p99</th><th scope="col" className="text-right">Max</th>
        </tr></thead>
        <tbody className="font-mono">
          {cards.filter((c) => views?.[c.id]).map((c) => {
            const t = sumSeconds(views[c.id].seconds, from, to)
            return (
              <tr key={c.id} className="border-b last:border-0">
                <th scope="row" className="py-1 pr-3 text-left font-sans font-normal">{c.label}</th>
                <td className="pr-3 text-right">{fmtN(t.started)}</td><td className="pr-3 text-right">{fmtN(t.completed)}</td>
                <td className={`pr-3 text-right ${t.failed ? 'text-danger' : ''}`}>{fmtN(t.failed)}</td><td className="pr-3 text-right">{fmtN(t.cut)}</td>
                <td className="pr-3 text-right">{fmtMs(t.p50)}</td><td className="pr-3 text-right">{fmtMs(t.p95)}</td><td className="pr-3 text-right">{fmtMs(t.p99)}</td>
                <td className="text-right">{fmtMs(t.maxMs)}</td>
              </tr>
            )
          })}
        </tbody>
      </table>
    )
  } else if (sel.kind === 'note') {
    title = sel.title
    body = <p className="text-xs">{sel.text}</p>
  }
  return (
    <section aria-label="Selection" className="border-t" style={{ maxHeight: height + 40 }}>
      <header className="flex items-center gap-2 px-3 py-1.5 text-xs">
        <span className="min-w-0 flex-1 truncate font-medium">{title}</span>
        {expect && <button type="button" className="text-primary hover:underline" onClick={() => onExpect?.(expect)}>Expect this</button>}
        <button type="button" onClick={onClose} aria-label="Close the drawer" className="rounded px-1.5 text-muted hover:bg-surface2">✕</button>
      </header>
      <div className="overflow-auto px-3 pb-2" style={{ maxHeight: height }}>
        {body}
        {err && <p className="text-xs text-danger">{err}</p>}
        {stmts && <StatementTable list={stmts} onExplore={onExplore && sel.card ? (s, opts) => onExplore(sel.card, s, opts) : null} />}
        {stmts === null && (sel.kind === 'segment' || sel.kind === 'error' || sel.kind === 'second') && !err && <p className="text-xs text-muted">Reading statements…</p>}
      </div>
    </section>
  )
}

function ErrorSparkline({ secs, cls }) {
  const pts = secs.map((s) => s.errors?.[cls] || 0)
  const max = Math.max(1, ...pts)
  if (!pts.some(Boolean)) return null
  const w = Math.max(60, Math.min(400, pts.length * 4))
  return (
    <svg width={w} height={18} className="mt-1 block" role="img" aria-label={`${cls} by second, peak ${max}`}>
      {pts.map((v, i) => v > 0 && <rect key={i} x={(i / pts.length) * w} width={Math.max(1, w / pts.length - 0.5)} y={18 - (v / max) * 17} height={(v / max) * 17} fill="#d33b4c" />)}
    </svg>
  )
}

// A plan is of a statement that reads or changes rows.
export const canPlan = (s) => /^\s*(?:\/\*[\s\S]*?\*\/\s*)*\(?\s*(?:select|insert|update|delete|replace|with|merge|table|values)\b/i.test(s.sql || '')

export function StatementTable({ list, onExplore }) {
  if (!list.length) return <p className="text-xs text-muted">No statements were kept for this stretch (the log keeps the last 2,000 and every one that failed or took over a second).</p>
  return (
    <table className="w-full text-[11px]">
      <thead>
        <tr className="border-b text-left text-muted">
          <th scope="col" className="py-1 pr-2">Session</th><th scope="col" className="pr-2">Run</th><th scope="col" className="pr-2">Start</th>
          <th scope="col" className="pr-2 text-right">Took</th><th scope="col" className="pr-2">Outcome</th><th scope="col">Statement</th>
          {onExplore && <th scope="col"><span className="sr-only">Open</span></th>}
        </tr>
      </thead>
      <tbody>
        {list.slice(-300).map((s, i) => (
          <tr key={i} className="border-b align-top last:border-0">
            <td className="py-0.5 pr-2 font-mono">{s.session}</td>
            <td className="pr-2 font-mono">{s.part && s.part !== 'body' ? s.part : s.iteration}{s.step > 0 && s.part === 'body' ? `.${s.step}` : ''}</td>
            <td className="pr-2 font-mono">{fmtS(s.start / 1000)}</td>
            <td className="pr-2 text-right font-mono">{fmtMs(s.end - s.start)}</td>
            <td className={`pr-2 ${s.outcome === 'ok' ? 'text-muted' : s.outcome === 'cut' ? 'text-warning' : 'text-danger'}`} title={s.message || ''}>
              {s.outcome}{s.class ? ` · ${s.class}` : ''}{s.code ? ` ${s.code}` : ''}{s.rows != null ? ` · ${fmtN(s.rows)} rows` : ''}
            </td>
            <td className="font-mono"><span title={s.full || s.sql}>{clip(s.sql, 110)}</span>{s.message && <div className="text-danger">{clip(s.message, 160)}</div>}</td>
            {onExplore && (
              <td className="whitespace-nowrap pl-2 text-right">
                {canPlan(s) && <button type="button" className="mr-2 text-primary hover:underline" onClick={() => onExplore(s, { plan: true })} title="Open this statement in a Database Explorer tab ready for its plan and its cost, with the values it ran with. It is not run there.">Plan and cost</button>}
                <button type="button" className="text-primary hover:underline" onClick={() => onExplore(s)} title={s.outcome && s.outcome !== 'ok' ? 'Open this statement in a Database Explorer tab, with its error and what the server knows about it. It is not run there.' : 'Open this statement in a Database Explorer tab, with the values it ran with. It is not run there.'}>Open in Explorer</button>
              </td>
            )}
          </tr>
        ))}
      </tbody>
    </table>
  )
}
