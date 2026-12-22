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
import { stripVertical } from '../../lib/dbxText.js'
import { cardsPayload, isInteger, loopReason, paramProblem, paramsIn, serverOf, tabCard, txControl } from '../../lib/dbxLoop.js'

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
export function LoopDialog({ tab, conn, sources, cards: made, notes: madeNotes = [], runs = 0, onClose }) {
  const [src, setSrc] = useState(sources ? sources[0].id : '')
  const [choices, setChoices] = useState({})
  const [edits, setEdits] = useState(runs ? { a: { count: runs } } : {}) // by card id: threads, count, txn
  const text = sources ? (sources.find((s) => s.id === src) || sources[0]).text : ''
  const names = useMemo(() => (sources ? paramsIn(text) : []), [sources, text])
  const { cards, notes } = useMemo(() => {
    if (!sources) return { cards: made || [], notes: madeNotes }
    const r = tabCard(tab, conn, text, choices)
    return { cards: [r.card], notes: r.notes }
  }, [sources, made, madeNotes, tab, conn, text, choices])
  const final = cards.map((c) => ({ ...c, ...edits[c.id] }))
  const edit = (id, p) => setEdits((e) => ({ ...e, [id]: { ...e[id], ...p } }))
  const whole = (v, lo, hi) => isInteger(v) && Number(v) >= lo && Number(v) <= hi
  const problem = paramProblem(names, tab?.params, choices)
    || (final.some((c) => !whole(c.threads, 1, 64)) ? 'Sessions is a number from 1 to 64.' : '')
    || (final.some((c) => !whole(c.count, 0, 1e12)) ? 'Runs is a whole number. 0 runs until stopped.' : '')
    || (final.some((c) => !(c.sql || '').trim()) ? 'A card has no statement.' : '')
  const accounts = [...new Set(final.map((c) => c.account).filter(Boolean))]
  const other = tab?.session?.user && accounts[0] && tab.session.user !== accounts[0] ? tab.session.user : ''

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
          {sources && sources.length > 1 && (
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
                  <span className="text-muted">{c.server}{c.database ? ` · ${c.database}` : ''}{c.account ? ` · as ${c.account}` : ''}</span>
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
          {accounts.length > 0 && (
            <p className="text-xs text-muted">
              {accounts.length === 1 ? <>The cards connect as <b className="font-medium text-fg">{accounts[0]}</b>, the account DBCanvas uses for {final.length > 1 ? 'these servers' : 'this server'}.</> : 'Each card connects as the account shown on it.'}
              {other ? ` This tab runs as ${other}, which a card cannot choose yet.` : ' A card cannot choose another account yet.'}
            </p>
          )}
        </div>
        <div className="flex items-center justify-end gap-2 border-t px-5 py-3">
          {problem && <span role="alert" className="mr-auto text-xs text-danger">{problem}</span>}
          <Button variant="outline" size="sm" onClick={onClose}>Cancel</Button>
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
