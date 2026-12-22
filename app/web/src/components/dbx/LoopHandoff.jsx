// LoopHandoff: takes a tab to the Query Runner, where a statement can run in a loop. What will be
// sent is shown first, and nothing starts when it arrives (lib/dbxLoop.js has the rules).
//   LoopHandoff  the button in the query bar: tab, conn, selRef (its selection, and current.at() the
//                statement at the cursor)
//   LoopDialog   the preview: cards ready made, or a tab to make one of
//   sendToLoop({conn, database, cards, notes}) sends cards from elsewhere (a lock wait, Repeat);
//                returns why it cannot, or ''. lib/dbxLoop.js holderWaiter makes the pair.
import { useEffect, useMemo, useState } from 'react'
import { createPortal } from 'react-dom'
import { Button, inputCls } from '../ui.jsx'
import { nudgeHandoff, sendHandoff } from '../../lib/handoff.js'
import { connName, runCell } from '../../lib/dbxNotebook.js'
import { cardToSpec, normalizeCard } from '../queryrun/model.js'
import { KeepButton } from './KeepButton.jsx'
import { stripVertical } from '../../lib/dbxText.js'
import { queryrunApi } from '../../lib/queryrunApi.js'
import { cardsPayload, gateOf, isInteger, loopReason, paramProblem, paramsIn, runnerNodeId, serverOf, tabCard, txControl } from '../../lib/dbxLoop.js'

function send(cards, notes) {
  sendHandoff('qr-cards', JSON.stringify(cardsPayload(cards, notes)))
  location.hash = 'queryrun'
  nudgeHandoff()
}

export function sendToLoop({ conn, database = '', cards = [], notes = [] }) {
  const why = loopReason(conn) || (cards.length ? '' : 'There is nothing to send.')
  if (!why) send(cards.map((c) => ({ database, ...serverOf(conn), ...c })), notes)
  return why
}

// tabSources is what of a tab can be sent: the selection or the statement at the cursor, and the
// whole editor. \G and \gx are the clients' and are left behind.
export function tabSources(tab, conn, selRef) {
  const clean = (t) => stripVertical(t || '', conn.engine).sql.trim()
  const picked = clean(selRef?.current ? selRef.current() : '')
  const at = clean(selRef?.current?.at ? selRef.current.at() : '')
  const whole = clean(tab.sql)
  return [
    ...(picked ? [{ id: 'sel', label: 'The selection', text: picked }] : []),
    ...(!picked && at && at !== whole.replace(/;\s*$/, '') ? [{ id: 'at', label: 'The statement at the cursor', text: at }] : []),
    { id: 'all', label: 'The whole editor', text: whole },
  ]
}

export function LoopHandoff({ tab, conn, selRef }) {
  const [open, setOpen] = useState(null)
  if (!conn) return null
  const why = loopReason(conn) || ((tab.sql || '').trim() ? '' : 'Write a statement first.')
  const start = () => setOpen(tabSources(tab, conn, selRef))
  return (
    <>
      <button type="button" onClick={start} disabled={!!why}
        className="rounded-md border px-2 py-1 text-xs hover:bg-surface2 disabled:cursor-not-allowed disabled:opacity-50"
        title={why || 'Send this statement to the Query Runner as a card, with this session\u2019s setup. You see it first, and nothing starts there.'}>
        Loop it in Query Runner
      </button>
      {open && <LoopDialog tab={tab} conn={conn} sources={open} onClose={() => setOpen(null)} />}
    </>
  )
}

const TXN = [['', 'None'], ['rollback', 'One per run, ends in rollback'], ['commit', 'One per run, ends in commit']]
const txnOf = (c) => (c.txn?.mode === 'iteration' ? (c.txn.end === 'rollback' ? 'rollback' : 'commit') : '')
const small = `${inputCls} !py-1 !text-xs`

// LoopDialog previews cards. With sources (a tab) it makes the card from the one chosen; with cards
// (a split) they are already made.
// gate is a watched value (lib/dbxLoop.js gateFrom) offered as the run condition; with it the
// statement to loop is written here, since the tab holds the one that was watched.
export function LoopDialog({ tab, conn, conns, sources, cards: made, notes: madeNotes = [], runs = 0, gate = null, onClose }) {
  const [src, setSrc] = useState(sources ? sources[0].id : '')
  const [choices, setChoices] = useState({})
  const [edits, setEdits] = useState(runs ? { a: { count: runs } } : {}) // by card id: threads, count, txn
  const [typed, setTyped] = useState(gate ? gate.body || '' : null)
  const [cond, setCond] = useState(gate ? { on: true, op: '>', value: String(gate.value ?? 0) } : null)
  const [held, setHeld] = useState({}) // the accounts of each server, by its key
  const text = typed !== null ? typed : sources ? (sources.find((s) => s.id === src) || sources[0]).text : ''
  const names = useMemo(() => (sources ? paramsIn(text) : []), [sources, text])
  const { cards, notes } = useMemo(() => {
    if (!sources) return { cards: made || [], notes: madeNotes }
    const r = tabCard(tab, conn, text, choices)
    return { cards: [r.card], notes: r.notes }
  }, [sources, made, madeNotes, tab, conn, text, choices])
  const final = cards.map((c) => ({ ...c, ...(cond?.on ? { gate: gateOf(gate, cond.op, cond.value) } : {}), ...edits[c.id] }))
  const edit = (id, p) => setEdits((e) => ({ ...e, [id]: { ...e[id], ...p } }))
  const whole = (v, lo, hi) => isInteger(v) && Number(v) >= lo && Number(v) <= hi
  const problem = paramProblem(names, tab?.params, choices)
    || (final.some((c) => !whole(c.threads, 1, 64)) ? 'Sessions is a number from 1 to 64.' : '')
    || (final.some((c) => !whole(c.count, 0, 1e12)) ? 'Runs is a whole number. 0 runs until stopped.' : '')
    || (final.some((c) => !(c.sql || '').trim()) ? (gate ? 'Write the statement to loop.' : 'A card has no statement.') : '')
    || (cond?.on && !/^-?\d+(\.\d+)?$/.test(cond.value.trim()) ? 'The run condition needs a number.' : '')
  const keyOf = (c) => `${c.stackId}/${c.nodeId}`
  const servers = [...new Set(cards.map(keyOf))].join(' ')

  // The accounts a card can connect as, by name; the password stays on the server.
  useEffect(() => {
    let live = true
    for (const c of new Map(cards.map((x) => [keyOf(x), x])).values()) {
      queryrunApi.accounts(c.stackId, c.nodeId).then((d) => { if (live) setHeld((h) => ({ ...h, [keyOf(c)]: d.accounts || [] })) }).catch(() => {})
    }
    return () => { live = false }
  }, [servers]) // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    const onKey = (e) => { if (e.key === 'Escape') { e.stopPropagation(); onClose() } }
    addEventListener('keydown', onKey, true)
    return () => removeEventListener('keydown', onKey, true)
  }, []) // eslint-disable-line react-hooks/exhaustive-deps

  const box = (
    <div className="fixed inset-0 z-[9400] flex items-center justify-center bg-black/40 p-4" onMouseDown={onClose}>
      <div role="dialog" aria-modal="true" aria-label="Loop it in Query Runner" onMouseDown={(e) => e.stopPropagation()}
        className="flex max-h-[85vh] w-full max-w-2xl flex-col rounded-2xl border bg-surface text-sm shadow-xl">
        <div className="border-b px-5 py-3">
          <h2 className="text-base font-semibold">Loop it in Query Runner</h2>
          <p className="mt-0.5 text-xs text-muted">{final.length === 1 ? 'This card is' : `These ${final.length} cards are`} added to the Query Runner{'\u2019'}s draft. Nothing starts until you press Run there.</p>
        </div>
        <div className="min-h-0 flex-1 space-y-3 overflow-auto px-5 py-3">
          {typed !== null && (
            <label className="block text-xs">The statement to loop
              <textarea value={typed} onChange={(e) => setTyped(e.target.value)} rows={3} spellCheck={false} placeholder="UPDATE orders SET \u2026"
                className="ui-input mt-1 w-full resize-y rounded-md border bg-bg p-2 font-mono text-xs outline-none focus:border-primary" />
            </label>
          )}
          {cond && (
            <div className="rounded-lg border p-3 text-xs">
              <label className="flex flex-wrap items-center gap-1.5">
                <input type="checkbox" checked={cond.on} onChange={(e) => setCond({ ...cond, on: e.target.checked })} />
                Run only while <code className="font-mono">{gate.label}</code>
                <select aria-label="Comparison" value={cond.op} disabled={!cond.on} onChange={(e) => setCond({ ...cond, op: e.target.value })} className={`${small} !w-auto`}>{['>', '>=', '<', '<=', '=', '!='].map((o) => <option key={o}>{o}</option>)}</select>
                <input aria-label="Value" value={cond.value} disabled={!cond.on} onChange={(e) => setCond({ ...cond, value: e.target.value })} className={`${small} !w-24`} />
                <span className="text-muted">It was {gate.value} when you picked it.</span>
              </label>
              <pre className="mt-1.5 whitespace-pre-wrap break-words font-mono text-[11px] text-muted">{gate.sql}</pre>
              {gate.note && <p className="mt-1 text-muted">{gate.note}</p>}
            </div>
          )}
          {typed === null && sources && sources.length > 1 && (
            <fieldset className="flex flex-wrap items-center gap-x-4 gap-y-1 text-xs">
              <legend className="sr-only">What to send</legend>
              {sources.map((s) => (
                <label key={s.id} className="inline-flex items-center gap-1.5">
                  <input type="radio" name="loop-src" checked={src === s.id} onChange={() => setSrc(s.id)} /> {s.label}
                </label>
              ))}
            </fieldset>
          )}
          {names.length > 0 && <Params names={names} values={tab?.params || {}} choices={choices} onChange={(n, c) => setChoices((x) => ({ ...x, [n]: c }))} />}
          {final.map((c) => {
            const own = txControl(c.sql).any
            return (
              <section key={c.id} aria-label={`Card ${c.label}`} className="rounded-lg border">
                <header className="flex flex-wrap items-center gap-2 border-b bg-surface2/50 px-3 py-1.5 text-xs">
                  <b className="font-semibold">{c.label}</b>
                  <span className="text-muted">{c.server}{c.database ? ` · ${c.database}` : ''}</span>
                  <Account card={c} held={held[keyOf(c)]} onChange={(account) => edit(c.id, { account })} />
                  {c.start?.kind === 'card' && <span className="ml-auto text-muted">{startText(c, final)}</span>}
                </header>
                <div className="space-y-2 p-3">
                  {c.setupSQL && <Script name="Setup, once per session" text={c.setupSQL} />}
                  <Script name="Body, each run" text={c.sql} />
                  <div className="flex flex-wrap items-center gap-x-4 gap-y-2 text-xs">
                    <label className="inline-flex items-center gap-1.5">Transaction
                      {own ? <span className="text-muted">the Body has its own</span> : (
                        <select className={`${small} !w-auto`} value={txnOf(c)} onChange={(e) => edit(c.id, { txn: { mode: e.target.value ? 'iteration' : '', isolation: e.target.value ? c.txn?.isolation || '' : '', end: e.target.value === 'rollback' ? 'rollback' : '' } })}>
                          {TXN.map(([v, l]) => <option key={v} value={v}>{l}</option>)}
                        </select>
                      )}
                      {!own && txnOf(c) && c.txn.isolation && <span className="text-muted">{c.txn.isolation}</span>}
                    </label>
                    <label className="inline-flex items-center gap-1.5">Sessions
                      <input type="number" min="1" max="64" className={`${small} !w-16`} value={c.threads} onChange={(e) => edit(c.id, { threads: e.target.value })} /></label>
                    <label className="inline-flex items-center gap-1.5" title="0 runs until stopped">Runs each
                      <input type="number" min="0" className={`${small} !w-20`} value={c.count} onChange={(e) => edit(c.id, { count: e.target.value })} /></label>
                  </div>
                </div>
              </section>
            )
          })}
          {notes.length > 0 && <ul className="list-inside list-disc space-y-0.5 text-xs text-muted">{notes.map((n) => <li key={n}>{n}</li>)}</ul>}
          {final.some((c) => c.account && c.account !== c.usual) && <p className="text-xs text-muted">What the run reads to time the cards and to end their statements still uses the server's usual account.</p>}
        </div>
        <div className="flex items-center justify-end gap-2 border-t px-5 py-3">
          {problem && <span role="alert" className="mr-auto text-xs text-danger">{problem}</span>}
          <Button variant="outline" size="sm" onClick={onClose}>Cancel</Button>
          <KeepButton variant="outline" disabled={!!problem} why={problem} title="Put these cards in the open notebook, where Run all starts them and keeps the outcome"
            cell={() => runCell({ name: final.length > 1 ? `${final[0].label} and ${final[1].label}` : final[0].label, cards: final.map((c, i) => cardToSpec(normalizeCard({ ...c, id: c.id || `c${i}` }, i))),
              about: (c) => { const f = final.find((x) => x.id === c.id) || {}; const on = (conns || [conn]).find((x) => x && String(x.stackId) === String(f.stackId) && runnerNodeId(x) === f.nodeId); return { connection: connName(on) || f.server || '', engine: on ? on.engine : '' } } })} />
          <Button size="sm" disabled={!!problem} why={problem} onClick={() => { send(final.map((c) => ({ ...c, threads: Number(c.threads), count: Number(c.count) })), notes); onClose() }}>Send to Query Runner</Button>
        </div>
      </div>
    </div>
  )
  return typeof document === 'undefined' ? box : createPortal(box, document.body)
}

export function startText(c, cards) {
  const o = cards.find((x) => x.id === c.start.card)
  const who = o ? o.label : 'the other card'
  if (c.start.event === 'finishes') return `starts when ${who} finishes`
  if (c.start.event === 'running') return `starts after ${who} has been running ${c.start.minRunningMs} ms`
  return `starts after ${who} starts`
}

// Account names who a card connects as, with a choice where DBCanvas holds more than one account.
export function Account({ card, held = [], onChange }) {
  const now = card.account || card.usual || ''
  if (held.length < 2) return now ? <span className="text-muted">as {now}</span> : null
  return (
    <label className="inline-flex items-center gap-1 text-muted">as
      <select aria-label={`Account of ${card.label}`} value={now} onChange={(e) => onChange(e.target.value === card.usual ? '' : e.target.value)} className={`${small} !w-auto`}>
        {!held.some((h) => h.name === now) && <option value={now}>{now}</option>}
        {held.map((h) => <option key={h.name} value={h.name}>{h.name} ({h.what})</option>)}
      </select>
    </label>
  )
}

function Script({ name, text }) {
  return (
    <div>
      <p className="mb-0.5 text-[11px] text-muted">{name}</p>
      <pre className="max-h-40 overflow-auto whitespace-pre-wrap rounded bg-bg p-2 font-mono text-xs">{text}</pre>
    </div>
  )
}

function Params({ names, values, choices, onChange }) {
  return (
    <div className="rounded-lg border p-3 text-xs">
      <p className="mb-1.5 text-muted">Parameters are sent as their current values. A whole number can change on every run instead.</p>
      <div className="space-y-1.5">
        {names.map((n) => {
          const c = choices[n] || {}
          const v = values[n]
          const pick = (kind) => onChange(n, kind === 'rand' ? { kind, a: String(Math.min(1, Number(v))), b: String(Math.max(1, Number(v))) } : { kind })
          return (
            <div key={n} className="flex flex-wrap items-center gap-2">
              <code className="min-w-[80px] font-mono">:{n}</code>
              {isInteger(v) ? (
                <select aria-label={`How :${n} is sent`} className={`${small} !w-auto`} value={c.kind || ''} onChange={(e) => pick(e.target.value)}>
                  <option value="">always {String(v)}</option>
                  <option value="rand">a random number</option>
                  <option value="thread">the session&apos;s number</option>
                  <option value="iteration">the run&apos;s number</option>
                </select>
              ) : <span className="text-muted">{v === undefined || v === '' ? 'no value yet: give it one in the editor' : `always ${v === null ? 'NULL' : String(v)}`}</span>}
              {c.kind === 'rand' && <>from <input aria-label={`Lowest :${n}`} className={`${small} !w-24`} value={c.a} onChange={(e) => onChange(n, { ...c, a: e.target.value })} />
                to <input aria-label={`Highest :${n}`} className={`${small} !w-24`} value={c.b} onChange={(e) => onChange(n, { ...c, b: e.target.value })} /></>}
            </div>
          )
        })}
      </div>
    </div>
  )
}
