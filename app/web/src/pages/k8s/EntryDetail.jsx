import { EntryHandOffs } from './HandOffs.jsx'
import { useEffect, useState } from 'react'
import { Button } from '../../components/ui.jsx'
import { fmtTime, fmtShort, inZone } from '../../lib/time.js'
import { k8sTimeApi } from '../../lib/k8sApi.js'
import { entryText, lasting, momentOf, whoText } from '../../lib/k8sTime.js'
import { CopyButton, MarkDot, Problem, SendToCase } from './timeParts.jsx'

// EntryDetail: one change of the journal: the object before and after it, who made it, and what
// followed. Props: { ctx, entry, onPick(entry), onOnly(uid) }.

// Answers are kept a while: stepping back and forth asks for the same ones.
const read = new Map()
export function readEntry(src, seq) {
  const key = `${src} ${seq}`
  let p = read.get(key)
  if (!p) {
    p = k8sTimeApi.entry(src, seq)
    p.catch(() => read.delete(key))
    read.set(key, p)
    if (read.size > 60) read.delete(read.keys().next().value)
    // What follows a change goes on arriving for a minute.
    setTimeout(() => read.delete(key), 60e3)
  }
  return p
}

export function useEntry(src, entry) {
  const [got, setGot] = useState({ seq: 0, data: null, err: '' })
  const seq = entry?.seq || 0
  const has = !!entry && entry.op !== 'gap' && entry.op !== 'bookmark' && entry.op !== 'mark'
  useEffect(() => {
    if (!has || !src) return undefined
    let over = false
    // A replay runs through changes faster than they are worth reading.
    const id = setTimeout(() => {
      readEntry(src, seq).then((data) => { if (!over) setGot({ seq, data, err: '' }) }).catch((e) => { if (!over) setGot({ seq, data: null, err: e.message }) })
    }, 120)
    return () => { over = true; clearTimeout(id) }
  }, [src, seq, has])
  return got.seq === seq ? { ...got, loading: false } : { data: null, err: '', loading: has }
}

export default function EntryDetail({ ctx, entry, onPick, onOnly }) {
  const { data, err, loading } = useEntry(ctx.src, entry)
  if (!entry) {
    return <Box title="No change picked"><p className="px-3 py-3 text-xs text-muted">Pick a row to see the object before and after it, who changed it and what followed. The board goes to that moment.</p></Box>
  }
  return <EntryView ctx={ctx} entry={entry} data={data} err={err} loading={loading} onPick={onPick} onOnly={onOnly} />
}

function Box({ title, sub, action, children }) {
  return (
    <section className="rounded-xl border bg-surface">
      <header className="flex items-start gap-2 border-b px-3 py-2">
        <div className="min-w-0 flex-1"><h3 className="truncate text-sm font-semibold text-fg">{title}</h3>{sub && <p className="text-xs text-muted">{sub}</p>}</div>
        {action}
      </header>
      {children}
    </section>
  )
}

export function EntryView({ ctx, entry, data, err, loading, onPick, onOnly }) {
  const at = momentOf(entry)
  const who = data?.byText || whoText(entry)
  const event = entry.event
  const followed = data?.followed || []
  return (
    <div className="flex min-w-0 flex-col gap-3">
      <Box title={entry.name ? `${entry.kind} ${entry.name}` : entry.op === 'gap' ? 'Not watched' : 'Bookmark'} sub={`${fmtShort(at, { seconds: true })} · ${entryText(entry)}`}
        action={data?.after || data?.before ? <CopyButton text={data.after || data.before} title={data.after ? 'Copy the YAML after this change' : 'Copy the YAML it last had'} /> : null}>
        {event && (
          <dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-1 px-3 py-2 text-xs">
            <dt className="text-muted">Message</dt><dd className="break-words">{event.message}</dd>
            {event.count > 1 && <><dt className="text-muted">Seen</dt><dd>{event.count} times{event.first ? ` since ${fmtTime(event.first)}` : ''}</dd></>}
          </dl>
        )}
        {entry.op === 'gap' && <p className="px-3 py-2 text-xs text-muted">From {fmtTime(entry.t)} to {fmtTime(entry.until)} the cluster was not watched. What is different after it changed at some time in between.</p>}
        {(entry.op === 'note' || entry.op === 'bookmark') && <p className="whitespace-pre-wrap break-words px-3 py-2 text-xs">{entry.text}{entry.by && <span className="text-muted">{` (${entry.by})`}</span>}</p>}
        {loading && <p role="status" className="px-3 py-2 text-xs text-muted">Reading what changed…</p>}
        {err && <div className="px-3 py-2"><Problem>{err}</Problem></div>}
        {data?.diff?.length > 0 && <Diff lines={data.diff} cut={data.diffCut} />}
        {data && !event && entry.op !== 'note' && (
          <p className="border-t px-3 py-2 text-xs text-muted">
            {who ? `Changed by ${who}.` : entry.op === 'del' ? 'Kubernetes does not say who deleted an object.' : 'Who changed it is not recorded.'}
            {data.wrote?.length > 0 && ` It wrote ${data.wrote.slice(0, 4).join(', ')}${data.wrote.length > 4 ? ` and ${data.wrote.length - 4} more` : ''}.`}
            {data.changesBefore === 0 && ' Nothing else changed in the 2 minutes before.'}
          </p>
        )}
        {entry.uid && (
          <div className="flex flex-wrap gap-1.5 border-t px-3 py-2">
            <Button size="sm" variant="outline" onClick={() => ctx.open?.(entry.uid, entry.op === 'del' ? 'history' : 'yaml')}>{entry.op === 'del' ? 'Its history' : 'Full YAML at this moment'}</Button>
            {ctx.openLogs && <Button size="sm" variant="outline" title="The logs, events and changes around this second, of the pods it is about" onClick={() => ctx.openLogs({ uid: entry.uid, t: at, seq: entry.seq })}>Logs at this moment</Button>}
            {onOnly && <Button size="sm" variant="outline" onClick={() => onOnly(entry.uid)}>Only this object</Button>}
            <SendToCase src={ctx.src} what={{ at, uid: entry.uid }} />
            <EntryHandOffs ctx={ctx} entry={entry} />
          </div>
        )}
      </Box>
      {data && entry.uid && (
        <Box title="What followed from it" sub="Changes to related objects in the next 60 s.">
          {followed.length === 0 && <p className="px-3 py-2 text-xs text-muted">Nothing related changed.</p>}
          <ul className="max-h-72 overflow-auto py-1">
            {followed.map((f) => (
              <li key={f.entry.seq}>
                <button type="button" onClick={() => onPick?.(f.entry)} className="flex w-full gap-2 px-3 py-1 text-left text-xs hover:bg-surface2">
                  <span className="w-12 shrink-0 text-right font-mono text-[11px] leading-[18px] text-muted">+{lasting(f.after)}</span>
                  <MarkDot entry={f.entry} />
                  <span className="min-w-0 break-words">{inZone(f.text)}{f.relation && <span className="text-muted">{` · ${f.relation}`}</span>}</span>
                </button>
              </li>
            ))}
          </ul>
          {data.followedCut > 0 && <p className="border-t px-3 py-1.5 text-xs text-muted">and {data.followedCut} more</p>}
        </Box>
      )}
    </div>
  )
}

const DIFF_CLS = { '-': 'bg-danger/10 text-danger', '+': 'bg-success/10 text-success', ' ': 'text-muted' }

// Diff is a YAML before and after, with what is the same folded.
export function Diff({ lines, cut, max = 'max-h-96' }) {
  return (
    <div className={`${max} overflow-auto py-2 font-mono text-[11px] leading-[18px]`}>
      {(lines || []).map((l, i) => (l.op === 'fold'
        ? <div key={i} className="bg-surface2 px-3 text-muted">{l.text || `${l.n} lines the same`}</div>
        : <div key={i} className={`flex whitespace-pre-wrap break-all px-3 ${DIFF_CLS[l.op] || ''}`}><span className="w-4 shrink-0 select-none">{l.op}</span><span className="min-w-0">{l.text}</span></div>))}
      {cut && <div className="px-3 text-muted">The rest is left out: this change touches more than 4,000 lines.</div>}
    </div>
  )
}
