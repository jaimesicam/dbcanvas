import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { Panel } from '../../components/DebugPanel.jsx'
import { inputCls } from '../../components/ui.jsx'
import { fmtTime, timeHover, useTimeZone } from '../../lib/time.js'
import { addWatch, changedRows, findLoaded, frameOf, kidsOf, objectsOf, readingOf, stampOf } from '../../lib/opdValues.js'
import ClusterDiff from './ClusterDiff.jsx'
import { ValueTree, undoLast, useEdits, useKids } from './ValueRow.jsx'
import YamlView from './YamlView.jsx'

// ValuesPane: what the selected frame holds. Props: { ctx, frame, stop, className }.
//   frame  Delve's frame number; the operator's own innermost frame when it is not given
//   stop   an earlier stop to show, read-only; the current one when it is not given
//
// Values stay on screen when the operator runs on and when an earlier stop is looked at, greyed and
// with the time they were read. Nothing of an old stop can be opened further, edited or revealed.

const VIEWS = [
  { id: 'tree', label: 'Tree', help: 'Every value of the function, one line each' },
  { id: 'yaml', label: 'YAML', help: 'A Kubernetes object as kubectl get -o yaml prints it' },
  { id: 'changed', label: 'Changed', help: 'Only what differs from the previous stop' },
]
const KEEP = 24 // stops and frames whose values stay in the page

export default function ValuesPane({ ctx = {}, frame: wanted, stop: asked, className = 'min-h-[220px] flex-1' }) {
  useTimeZone()
  const state = ctx.state || {}
  const last = useRef(null)
  if (state.stop) last.current = { src: ctx.src, stop: state.stop }
  const reading = readingOf({ state, stop: asked, last: last.current?.src === ctx.src ? last.current?.stop : null })
  const { stop, kind } = reading
  const live = kind === 'now'
  const frame = wanted ?? frameOf(stop)
  const base = stampOf(ctx.src, stop, frame)

  // ---- reading: { stamp, roots, at } by stop and frame
  const cache = useRef(new Map())
  const kept = useRef(new Map()) // what was opened, by stamp
  const [, draw] = useState(0)
  const { turn } = useEdits() // a change anywhere is a reason to read again
  const [err, setErr] = useState({ base: '', text: '' })
  const [busy, setBusy] = useState(false)
  const put = useCallback((key, value) => {
    const m = cache.current
    m.delete(key); m.set(key, value)
    for (const k of [...m.keys()].slice(0, Math.max(0, m.size - KEEP))) { kept.current.delete(m.get(k).stamp); m.delete(k) }
    draw((n) => n + 1)
  }, [])
  useEffect(() => {
    if (!base) return undefined
    let on = true
    const say = (e) => { if (on) setErr({ base, text: e.message }) }
    if (live) {
      setBusy(true); setErr({ base: '', text: '' })
      ctx.call('values', { frame, mode: 'tree' }).then((r) => {
        if (on) put(base, { stamp: `${base}|${turn}`, at: Date.now(), roots: [{ id: 'args', label: 'Arguments', values: r?.args || [] }, { id: 'locals', label: 'Locals', values: r?.locals || [] }] })
      }).catch(say).finally(() => { if (on) setBusy(false) })
    } else if (!cache.current.has(base)) {
      const saved = stop.values ? Promise.resolve(stop) : ctx.call('stop', { n: stop.n })
      saved.then((s) => {
        const values = frame === (s?.valuesOf || 0) ? kidsOf(s?.values || []).list : []
        if (on && !cache.current.has(base)) put(base, { stamp: base, at: stop.at, saved: true, roots: values.length ? [{ id: 'saved', label: '', values }] : [] })
      }).catch(say)
    }
    return () => { on = false }
  }, [base, live, turn]) // eslint-disable-line react-hooks/exhaustive-deps
  const got = cache.current.get(base) || null
  const roots = got?.roots || NONE
  const tree = useKids({ ctx, stamp: got?.stamp || '', live, keep: kept.current })

  // ---- what is asked of them
  const [view, setView] = useState('tree')
  const [picked, setPicked] = useState(null) // the value the YAML view reads
  const [compare, setCompare] = useState(null)
  const [q, setQ] = useState('')
  const search = useFind({ ctx, frame, live, q, stamp: got?.stamp })
  useEffect(() => { setCompare((c) => (c && live ? c : null)); setPicked(null) }, [frame, stop?.n, live]) // eslint-disable-line react-hooks/exhaustive-deps
  const found = useMemo(() => {
    if (!q.trim()) return null
    const here = findLoaded(roots, tree.kids, q)
    const have = new Set(here.map((r) => r.path))
    const more = (search.list || []).filter((x) => !have.has(x.path)).map((x) => ({ type: 'value', key: `found:${x.path}`, depth: 0, path: x.path, container: 0, can: false, open: false, v: { name: x.path, expr: x.path, ...(typeof x.value === 'string' ? { text: x.value, type: x.type || '' } : x.value) } }))
    return [...here.map((r) => ({ ...r, depth: 0 })), ...more]
  }, [q, roots, tree.kids, search.list])
  const changed = useMemo(() => changedRows(roots, tree.kids).map((r) => ({ ...r, depth: 0 })), [roots, tree.kids])
  const objects = useMemo(() => objectsOf(roots, tree.kids), [roots, tree.kids])

  const act = {
    onYaml: (v) => { setPicked(v); setView('yaml'); setQ('') },
    onCompare: (v) => setCompare(v),
    onWatch: (expr) => { ctx.notify?.(addWatch(ctx.target?.operator, expr) ? `${expr} is read again at every stop, under Watches.` : `${expr} is watched already.`) },
  }
  const common = { ctx, frame, live, stamp: got?.stamp || '', roots, tree, ...act }
  const chips = (
    <div role="group" aria-label="How to show the values" className="flex gap-1">
      {VIEWS.map((v) => (
        <button key={v.id} type="button" aria-pressed={view === v.id} title={v.help} onClick={() => setView(v.id)}
          className={`rounded-full border px-2.5 py-0.5 text-[11px] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary/50 ${view === v.id ? 'border-primary/40 bg-primary/15 font-medium text-primary' : 'text-muted hover:bg-surface2 hover:text-fg'}`}>
          {v.label}{v.id === 'changed' && changed.length > 0 ? ` ${changed.length}` : ''}
        </button>
      ))}
    </div>
  )

  return (
    <Panel id="values" title="Values" action={chips} className={className} bodyClass="flex min-h-0 flex-col">
      {kind === 'none' ? <p className="p-3 text-xs text-muted">{state.status === 'running' ? 'The operator runs. Its values appear here when it stops.' : 'Values appear here when the operator is stopped at a marker.'}</p> : (
        <>
          <StaleLine kind={kind} got={got} stop={stop} />
          <div className="flex shrink-0 items-center gap-2 px-3 pb-1 pt-2">
            <label className="flex min-w-0 flex-1 items-center gap-1.5 text-muted">
              <Icon.Search size={13} className="shrink-0" /><span className="sr-only">Search the values by name or content</span>
              <input type="search" value={q} onChange={(e) => setQ(e.target.value)} onKeyDown={(e) => { if (e.key === 'Escape' && q) { e.stopPropagation(); setQ('') } }} placeholder="Name or content" className={`${inputCls} py-1 text-[11px]`} />
            </label>
            {live && state.canUndo && ctx.driving !== false && <button type="button" className="shrink-0 rounded-lg border px-2 py-1 text-[11px] hover:bg-surface2" title="Writes back the value that was there before the last change" onClick={() => undoLast(ctx).catch((e) => setErr({ base, text: e.message }))}>Undo the last change</button>}
          </div>
          {err.text && err.base === base && <p role="alert" className="px-3 py-1 text-xs text-danger">{err.text}</p>}
          <div className="min-h-0 flex-1 overflow-auto">
            {!got ? (err.base !== base && <p className="px-3 py-2 text-xs text-muted" role="status">Reading…</p>)
              : found ? (
                <>
                  <p className="px-3 text-[11px] text-muted" role="status">{foundText({ n: found.length, search, live })}</p>
                  <ValueTree {...common} rows={found} label="Values found" />
                </>
              ) : view === 'yaml' ? (
                <YamlView ctx={ctx} frame={frame} live={live} stamp={got.stamp} where={`${ctx.src}|${stop.frames?.find((f) => f.i === frame)?.name || ''}`} objects={objects} value={picked} onPick={setPicked} />
              ) : view === 'changed' ? (
                <ValueTree {...common} rows={changed} label="Values that changed" empty={stop.n > 1 ? 'Nothing that was read differs from the previous stop. Open more of the tree to compare more.' : 'This is the first stop: there is nothing to compare with.'} />
              ) : (
                <ValueTree {...common} label="Values of this function" empty={got.saved ? 'No values were saved of this function at this stop.' : 'This function has no arguments and no locals here.'} />
              )}
          </div>
          {compare && <ClusterDiff ctx={ctx} frame={frame} live={live} value={compare} objects={objects} onPick={setCompare} onClose={() => setCompare(null)} bare />}
          <p className="shrink-0 border-t px-3 py-1.5 text-[11px] text-muted">
            {busy ? 'Reading again…' : <><span className="text-primary" aria-hidden="true">△ </span>and a tint: changed since the previous stop. Secrets stay masked until revealed.</>}
            {live && objects.length > 0 && !compare && <> <button type="button" className="text-primary hover:underline" onClick={() => setCompare(objects[0])}>Compare with the cluster</button></>}
          </p>
        </>
      )}
    </Panel>
  )
}
const NONE = []

// StaleLine says that what is shown is not what the operator holds now.
export function StaleLine({ kind, got, stop }) {
  if (kind === 'now' || !stop) return null
  const at = got?.at || stop.at
  return (
    <p role="status" className="flex shrink-0 items-start gap-1.5 border-b bg-surface2/60 px-3 py-1.5 text-[11px] text-muted" title={timeHover(at)}>
      <Icon.Timeline size={13} className="mt-0.5 shrink-0" />
      <span>{kind === 'ran' ? `The operator went on. These were read at ${fmtTime(at)}.` : `Stop ${stop.n}, read at ${fmtTime(at)}. It cannot be changed or opened further.`}</span>
    </p>
  )
}

export function foundText({ n, search, live }) {
  const s = n === 1 ? '1 value' : `${n} values`
  if (!live) return `${s} among those that were read at that stop.`
  if (search?.err) return `${s} among those that are open. ${search.err}`
  return search?.busy ? `${s} so far, looking deeper…` : `${s} in this function.`
}

// useFind asks the server to look through the whole frame, a moment after the typing stops.
function useFind({ ctx, frame, live, q, stamp }) {
  const [r, setR] = useState({ q: '', list: null })
  const s = q.trim()
  useEffect(() => {
    if (!live || s.length < 2) { setR({ q: s, list: null }); return undefined }
    let on = true
    setR({ q: s, list: null, busy: true })
    const t = setTimeout(() => {
      ctx.call('find', { q: s, frame }).then((x) => { if (on) setR({ q: s, list: (x?.values || []).filter((v) => v?.path) }) }).catch((e) => { if (on) setR({ q: s, list: null, err: e.message }) })
    }, 250)
    return () => { on = false; clearTimeout(t) }
  }, [s, frame, live, stamp]) // eslint-disable-line react-hooks/exhaustive-deps
  return r
}

