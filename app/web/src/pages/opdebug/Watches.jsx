import { useCallback, useEffect, useRef, useState, useSyncExternalStore } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { Panel } from '../../components/DebugPanel.jsx'
import { Button, inputCls } from '../../components/ui.jsx'
import { Help } from '../../components/Tooltip.jsx'
import { useTimeZone } from '../../lib/time.js'
import { addWatch, callIn, frameOf, readingOf, removeWatch, replaceWatch, stampOf, subscribeWatches, watchList } from '../../lib/opdValues.js'
import { exampleOf } from '../../lib/opdMarkers.js'
import { StaleLine } from './ValuesPane.jsx'
import { ValueTree, iconBtn, useEdits } from './ValueRow.jsx'

// Watches: expressions that are read again at every stop, in the frame that is looked at.
// Props: { ctx, frame, stop, className }. They are remembered in this browser for each operator.
// Function calls and the idle time are set in the session menu, not here.

export function useWatches(operator) {
  const get = useCallback(() => watchList(operator), [operator])
  return useSyncExternalStore(subscribeWatches, get, get)
}

const helpFor = (operator) => `Write it as Go: ${exampleOf(operator).size}, sfs.Status, len(list.Items), pod.Labels["app.kubernetes.io/component"]. It is read in the function selected on the call stack, at every stop.`

export default function Watches({ ctx = {}, frame: wanted, stop: asked, className = 'shrink-0' }) {
  useTimeZone()
  const operator = ctx.target?.operator
  const list = useWatches(operator)
  const state = ctx.state || {}
  const last = useRef(null)
  if (state.stop) last.current = { src: ctx.src, stop: state.stop }
  const { kind, stop } = readingOf({ state, stop: asked, last: last.current?.src === ctx.src ? last.current?.stop : null })
  const live = kind === 'now'
  const frame = wanted ?? frameOf(stop)
  const stamp = stampOf(ctx.src, stop, frame)
  const [draft, setDraft] = useState('')
  const [editing, setEditing] = useState('')
  const [got, setGot] = useState({ stamp: '', at: 0, by: {} }) // by: expression -> value, or { err }
  const { turn } = useEdits()

  const read = got.stamp === `${stamp}|${turn}|${!!state.allowCalls}`
  useEffect(() => {
    if (!live) return undefined
    const mark = `${stamp}|${turn}|${!!state.allowCalls}`
    const want = list.filter((e) => !(read && got.by[e]) && (state.allowCalls || !callIn(e)))
    if (!want.length) return undefined
    let on = true
    Promise.all(want.map((expr) => ctx.call('eval', { expr, frame, watch: true }).then((v) => [expr, v], (e) => [expr, { err: e.message }]))).then((all) => {
      if (on) setGot((p) => ({ stamp: mark, at: Date.now(), of: stop, by: { ...(p.stamp === mark ? p.by : {}), ...Object.fromEntries(all) } }))
    })
    return () => { on = false }
  }, [stamp, live, list, turn, state.allowCalls]) // eslint-disable-line react-hooks/exhaustive-deps

  // An earlier stop has what was saved with it, and nothing of another.
  const saved = !live && asked ? {} : null
  for (const v of (saved && asked.watches) || []) saved[v.expr || v.name] = v
  const by = saved || got.by
  const current = live ? read : false
  const add = () => { if (addWatch(operator, draft)) setDraft(''); else if (draft.trim()) { ctx.notify?.(`${draft.trim()} is watched already.`); setDraft('') } }
  const asks = callIn(draft)
  return (
    <Panel id="watches" title="Watches" className={className} bodyClass="overflow-auto" action={<Help text={helpFor(operator)} />}>
      {!live && list.length > 0 && (saved || got.at > 0) && <StaleLine kind={kind === 'none' ? 'ran' : kind} got={saved ? { at: asked.at } : got} stop={saved ? asked : stop || got.of} />}
      <div className="flex items-center gap-1 px-3 pt-2">
        <input aria-label="Expression to watch" spellCheck={false} className={`${inputCls} py-1 font-mono text-[11px]`} placeholder={exampleOf(operator).value} value={draft} onChange={(e) => setDraft(e.target.value)} onKeyDown={(e) => { if (e.key === 'Enter') { e.preventDefault(); add() } }} />
        <Button size="sm" variant="outline" disabled={!draft.trim()} onClick={add} aria-label="Watch the expression"><Icon.Plus size={14} /></Button>
      </div>
      {asks && <p className="px-3 pt-1 text-[11px] text-muted">{callGate(asks, state.allowCalls)}</p>}
      {list.length === 0 ? <p className="px-3 py-2 text-xs text-muted">Nothing is watched. An expression added here is read again at every stop.</p> : (
        <ul className="py-1">
          {list.map((expr) => {
            const v = by[expr]
            const call = callIn(expr)
            const gated = live && call && !state.allowCalls
            const tools = (
              <span className="flex shrink-0">
                <button type="button" aria-label={`Change the expression ${expr}`} title="Change the expression" onClick={() => setEditing(expr)} className={iconBtn}><Icon.Code size={12} /></button>
                <button type="button" aria-label={`Stop watching ${expr}`} title="Stop watching it" onClick={() => removeWatch(operator, expr)} className={iconBtn}><Icon.Close size={12} /></button>
              </span>
            )
            return (
              <li key={expr} data-watch={expr}>
                {editing === expr ? <EditExpr expr={expr} onDone={(x) => { setEditing(''); if (x && x !== expr) replaceWatch(operator, expr, x) }} />
                  : v && !v.err && !gated ? (
                    <ValueTree ctx={ctx} label={expr} frame={frame} live={live && current} stamp={`${got.stamp}|${expr}`} extra={(r) => r.depth === 0 && tools}
                      roots={[{ id: expr, label: '', values: [{ ...v, name: expr, expr }] }]} />
                  ) : (
                    <div className="flex items-start gap-1 px-3 py-0.5 text-[11px] leading-[19px]">
                      <span className="ml-4 max-w-[45%] shrink-0 break-words font-mono">{expr}</span>
                      <span className="min-w-0 flex-1 break-words">
                        {gated ? <span className="text-muted">{callGate(call, false)}</span> : v?.err ? <span className={live ? 'text-warning' : 'text-muted'}>{errWords(v.err)}</span>
                          : <span className="text-muted">{live ? 'Reading…' : saved ? 'Not read at that stop.' : 'Read at the next stop.'}</span>}
                      </span>{tools}
                    </div>
                  )}
              </li>
            )
          })}
        </ul>
      )}
    </Panel>
  )
}

export const callGate = (name, allowed) => (allowed
  ? `${name} runs inside the operator each time it is read, against the real cluster.`
  : `${name} is a function: reading it runs it inside the operator, against the real cluster. Allow function calls in the session menu first.`)

// errWords is Delve's refusal in plain words where it is one everybody meets.
export function errWords(text) {
  const s = String(text || '')
  const m = /could not find symbol (?:value for )?(\S+)/.exec(s)
  if (m) return `There is no ${m[1]} in this function.`
  if (/nil pointer dereference|unreadable/.test(s)) return `Something on the way to it is nil. (${s})`
  return s
}

function EditExpr({ expr, onDone }) {
  const [s, setS] = useState(expr)
  return (
    <div className="flex items-center gap-1 px-3 py-0.5">
      <input autoFocus aria-label={`Change the expression ${expr}`} spellCheck={false} value={s} onChange={(e) => setS(e.target.value)} className={`${inputCls} py-0.5 font-mono text-[11px]`}
        onKeyDown={(e) => { e.stopPropagation(); if (e.key === 'Enter') onDone(s.trim()); if (e.key === 'Escape') onDone('') }} />
      <button type="button" aria-label="Use it" title="Use it (Enter)" onClick={() => onDone(s.trim())} className={iconBtn}><Icon.Check size={13} /></button>
      <button type="button" aria-label="Leave it" title="Leave it (Esc)" onClick={() => onDone('')} className={iconBtn}><Icon.Close size={13} /></button>
    </div>
  )
}
