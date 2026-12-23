import { useEffect, useRef, useState } from 'react'
import { k8sWhy, k8sLogTail } from '../../lib/k8sApi.js'
import { fmtTime } from '../../lib/time.js'

// WhyTab: why an object is not healthy, in a sentence, with the facts it rests on and what would
// help. The reading is made on the server (app/k8swhy.go) from the object, its events and what it
// is related to; for a container that fails, the end of its log is read here and drawn below.
//
//   ctx   the page's: src, live, at, open(uid, tab)    obj   the object

const LOG_LINES = 12
const REFRESH_MS = 10000

const DOT = { ok: 'bg-success', warn: 'bg-warning', bad: 'bg-danger', done: 'bg-muted' }
const WORD = { ok: 'fine', warn: 'to look at', bad: 'wrong', done: 'finished' }

// whySign changes when the object does, so that the reading is asked for again.
export const whySign = (obj) => (obj ? [obj.tone, obj.summary, obj.eventsN || 0, ...(obj.props || []).map((p) => `${p.key}=${p.value}`)].join('\n') : '')

function Fact({ f, self, onOpen }) {
  const to = f.to && f.to !== self && onOpen ? f.to : ''
  return (
    <li className="grid grid-cols-[14px_1fr] gap-x-1.5 border-b px-3 py-2">
      <span className={`mt-[5px] h-2 w-2 rounded-full ${DOT[f.tone] || 'border border-muted'}`} title={WORD[f.tone]} aria-hidden="true" />
      <div className="min-w-0">
        {to
          ? <button type="button" onClick={() => onOpen(to)} className="max-w-full break-words text-left font-medium text-fg hover:text-primary hover:underline" title="Open it">{f.text}</button>
          : <div className="break-words font-medium text-fg">{f.text}</div>}
        {f.detail && <div className="break-words text-xs text-muted">{f.detail}</div>}
        <div className="break-words font-mono text-[11px] text-primary">{f.source}</div>
      </div>
    </li>
  )
}

// WhyLog is the end of the log that a reading names, and the way to all of it.
// The kubelet's stamp has nanoseconds and is in UTC: the time of day is what helps here.
const shortStamp = (l) => l.replace(/^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?Z(?= |$)/, (t) => fmtTime(t))

function WhyLog({ log, tail, onOpen }) {
  const lines = tail?.lines || []
  return (
    <section className="border-b px-3 py-2">
      <div className="flex items-center gap-2">
        <h4 className="min-w-0 flex-1 font-semibold text-fg">{`${lines.length > 1 ? `The last ${lines.length} lines` : 'The end'} of ${log.container}'s log${log.previous ? ', previous run' : ''}`}</h4>
        <button type="button" onClick={onOpen} className="shrink-0 rounded-lg border px-2 py-0.5 text-xs text-fg hover:bg-surface2">Open the log</button>
      </div>
      {lines.length > 0
        ? <pre tabIndex={0} aria-label="Log lines" className="mt-1.5 max-h-56 overflow-auto whitespace-pre-wrap break-all rounded-lg border bg-bg px-2 py-1.5 font-mono text-[11px] leading-relaxed text-fg">{lines.map(shortStamp).join('\n')}</pre>
        : <p className="mt-1 break-words text-xs text-muted">{!tail ? 'Reading the log…' : tail.note || 'That run wrote nothing.'}</p>}
    </section>
  )
}

// WhyReading draws one reading. self is the object's own uid.
export function WhyReading({ why, tail, self, onOpen }) {
  const facts = why.facts || []
  const fixes = why.fixes || []
  const raw = why.raw || []
  return (
    <>
      <div className="border-b px-3 py-3">
        <p className="break-words text-[15px] leading-snug text-fg">{why.lead}</p>
        {why.body && <p className="mt-1.5 break-words text-xs text-muted">{why.body}</p>}
      </div>
      {facts.length > 0 && <ul aria-label="What this rests on">{facts.map((f, i) => <Fact key={`${i} ${f.text}`} f={f} self={self} onOpen={onOpen} />)}</ul>}
      {fixes.length > 0 && (
        <section className="border-b px-3 py-2">
          <h4 className="font-semibold text-fg">{why.fixLead || 'It would help if'}</h4>
          {fixes.length === 1
            ? <p className="mt-0.5 break-words text-xs text-muted">{`${fixes[0]}.`}</p>
            : (
              <ul className="mt-0.5 space-y-0.5 text-xs text-muted">
                {fixes.map((f, i) => <li key={f} className="break-words">{`${f}${i < fixes.length - 1 ? ', or' : '.'}`}</li>)}
              </ul>
            )}
        </section>
      )}
      {why.log && <WhyLog log={why.log} tail={tail} onOpen={() => onOpen?.(why.log.uid || self, 'logs', { container: why.log.container, previous: !!why.log.previous })} />}
      {raw.length > 0 && (
        <details className="px-3 py-2">
          <summary className="cursor-pointer text-xs text-muted hover:text-fg">{`The ${raw.length === 1 ? 'message' : `${raw.length} messages`} this was read from`}</summary>
          {raw.map((m) => <pre key={m} className="mt-1.5 whitespace-pre-wrap break-words rounded-lg border bg-bg px-2 py-1.5 font-mono text-[11px] text-fg">{m}</pre>)}
        </details>
      )}
    </>
  )
}

export default function WhyTab({ ctx, obj }) {
  const src = ctx?.src || ''
  const at = ctx?.at || null
  const live = ctx?.live !== false && !at
  const uid = obj?.uid || obj?.key || ''
  const gone = !!obj?.gone
  const sign = whySign(obj)
  const [why, setWhy] = useState(null)      // { of, data }
  const [err, setErr] = useState('')
  const [tail, setTail] = useState(null)    // { of, lines, note }
  const [tick, setTick] = useState(0)
  const run = useRef(0)

  // The reasons of what it depends on change without this object changing.
  useEffect(() => {
    if (!live || gone) return undefined
    const t = setInterval(() => { if (!document.hidden) setTick((n) => n + 1) }, REFRESH_MS)
    return () => clearInterval(t)
  }, [live, gone])

  const of = `${src} ${uid} ${at || ''}`
  useEffect(() => {
    if (!src || !uid || gone) return
    const id = ++run.current
    k8sWhy(src, uid, at || undefined).then(
      (data) => { if (run.current === id) { setWhy({ of, data }); setErr('') } },
      (e) => { if (run.current === id) setErr(e.message) },
    )
  }, [of, src, uid, at, gone, sign, tick])

  const now = why?.of === of ? why.data : null
  const log = now?.log || null
  // A log is read again when it is another run's, or the reading says something else.
  const logOf = log ? JSON.stringify([of, log, now.lead, (now.facts || []).map((f) => f.text)]) : ''
  useEffect(() => {
    if (!logOf) return undefined
    let over = false
    k8sLogTail(src, log, LOG_LINES, at || undefined).then(
      (r) => { if (!over) setTail({ of, ...r }) },
      (e) => { if (!over) setTail({ of, lines: [], note: `The log could not be read: ${e.message}` }) },
    )
    return () => { over = true }
  }, [logOf]) // eslint-disable-line react-hooks/exhaustive-deps

  if (gone) return <p className="px-3 py-3 text-sm text-muted">It is no longer in the cluster. Its history says what happened to it last.</p>
  return (
    <div className="min-h-0 flex-1 overflow-auto text-sm" aria-busy={!now && !err}>
      {err && <p role="alert" className="border-b px-3 py-2 text-xs text-warning">{err}</p>}
      {now
        ? <WhyReading why={now} tail={tail?.of === of ? tail : null} self={uid} onOpen={ctx?.open} />
        : !err && <p className="px-3 py-3 text-muted">Reading…</p>}
    </div>
  )
}
