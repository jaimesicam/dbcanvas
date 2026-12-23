import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { Button, Field, inputCls } from '../../components/ui.jsx'
import { fmtDateTime } from '../../lib/time.js'
import { k8sTellApi } from '../../lib/k8sApi.js'
import { Problem, Window } from './timeParts.jsx'
import { WORDS } from './bits.jsx'

// TellMe: the toolbar's "Tell me when…" button, its form and the list of what is waited for.
// Props: { ctx }.
//
// The server keeps the conditions and looks at them after every change (app/k8salarms.go), so
// this page can be closed. Anything on the page can open the form about itself: tellMe({ obj, key })
// for a property, tellMe({ obj }) for an object, tellMe({ op }) for an operation.

const EVENT = 'k8s-tell-me'
export const tellMe = (about) => { if (typeof window !== 'undefined') window.dispatchEvent(new CustomEvent(EVENT, { detail: about || {} })) }

export default function TellMe({ ctx = {} }) {
  const [about, setAbout] = useState(null)
  const [list, setList] = useState([])
  const { live, src } = ctx
  const read = useCallback(() => {
    if (!live || !src) return
    k8sTellApi.list(src).then((r) => setList(r?.alarms || [])).catch(() => { /* the form says what is wrong */ })
  }, [live, src])
  // One that comes true writes a mark in the journal.
  const marks = useMemo(() => (ctx.entries || []).reduce((n, e) => n + (e.op === 'mark' ? 1 : 0), 0), [ctx.entries])
  useEffect(() => { setList([]); read() }, [read])
  useEffect(() => { if (marks) read() }, [marks]) // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => {
    const on = (e) => setAbout(e.detail)
    window.addEventListener(EVENT, on)
    return () => window.removeEventListener(EVENT, on)
  }, [])
  if (!live) return null
  const waiting = list.filter(isWaiting).length
  return (
    <>
      <Button size="sm" variant="outline" onClick={() => setAbout({})} title="Get a notification when something on this cluster comes true">
        <Icon.Bell size={13} /><span className={WORDS}>Tell me when…</span>{waiting > 0 && <span className="rounded-full bg-primary/15 px-1.5 text-[11px] font-semibold text-primary" title={`${waiting} waited for`}>{waiting}</span>}
      </Button>
      {about && (
        <Window title="Tell me when" sub="You get a notification and the recording gets a mark. It works with this page closed." onClose={() => setAbout(null)}>
          <TellForm key={JSON.stringify([about.obj?.key, about.key, about.op?.id])} ctx={ctx} about={about} onSaved={read} />
          <TellList list={list} ctx={ctx} onChange={read} />
        </Window>
      )}
    </>
  )
}

export const isWaiting = (a) => !a.firedAt || a.repeat

const KINDS = [
  { id: 'property', label: 'A property of an object reaches a value or changes' },
  { id: 'tone', label: 'An object becomes healthy or broken' },
  { id: 'operation', label: 'Something in progress ends' },
  { id: 'restart', label: 'A pod restarts' },
  { id: 'object', label: 'An object appears or goes away' },
]

export const objectName = (o) => `${o.kind} ${o.namespace ? `${o.namespace}/` : ''}${o.name}`

// startOf is the form as it opens on something of the page.
export function startOf({ obj, key, op } = {}, objects = []) {
  const f = { kind: 'property', object: obj ? objectName(obj) : '', key: key || '', when: 'is', value: '', operation: op?.id || '', namespace: '', name: '', objKind: 'Pod', then: '', repeat: false }
  if (op) return { ...f, kind: 'operation' }
  if (key) {
    // The value it has is the one to wait away from, or the word it should become.
    const v = obj?.props?.find((p) => p.key === key)?.value || ''
    const n = /^(\d+)\/(\d+)$/.exec(v)
    if (n && n[1] !== n[2]) return { ...f, value: `${n[2]}/${n[2]}` }
    if (/^(state|status|phase)$/i.test(key) && !/^(ready|running|succeeded)$/i.test(v)) return { ...f, value: 'ready' }
    return { ...f, when: 'changes' }
  }
  if (obj) return { ...f, kind: 'tone', when: obj.tone === 'ok' || obj.tone === 'done' ? 'bad' : 'ok' }
  const cr = objects.find((o) => !o.gone && o.props?.some((p) => p.key === 'State') && /cluster|mongodb|mysql/i.test(o.kind))
  return cr ? { ...f, object: objectName(cr), key: 'State', value: 'ready' } : f
}

// specOf is the condition as the server takes it, or what is still missing as { error }.
export function specOf(f, { objects = [], operations = [] } = {}) {
  const more = { ...(f.then ? { then: f.then } : {}), ...(f.repeat && f.kind !== 'operation' ? { repeat: true } : {}) }
  if (f.kind === 'operation') {
    const op = operations.find((o) => o.id === f.operation)
    return op ? { kind: 'operation', operation: op.id, title: op.title, ...more } : { error: 'Pick what should end.' }
  }
  if (f.kind === 'restart') return { kind: 'restart', namespace: f.namespace || undefined, name: f.name.trim() || undefined, ...more }
  if (f.kind === 'object') {
    if (!f.objKind.trim()) return { error: 'Say which kind of object.' }
    return { kind: 'object', objKind: f.objKind.trim(), namespace: f.namespace || undefined, name: f.name.trim() || undefined, when: f.when === 'disappears' ? 'disappears' : 'appears', ...more }
  }
  const obj = objects.find((o) => !o.gone && objectName(o) === f.object.trim())
  if (!obj) return { error: f.object.trim() ? 'There is no such object now. Pick one from the list.' : 'Pick an object.' }
  const at = { objKind: obj.kind, namespace: obj.namespace || undefined, name: obj.name }
  if (f.kind === 'tone') return { kind: 'tone', ...at, when: f.when === 'bad' ? 'bad' : 'ok', ...more }
  if (!f.key) return { error: 'Pick a property.' }
  const when = ['is', 'not', 'changes'].includes(f.when) ? f.when : 'is'
  if (when !== 'changes' && !f.value.trim()) return { error: 'Say which value.' }
  return { kind: 'property', ...at, key: f.key, when, ...(when === 'changes' ? {} : { value: f.value.trim() }), ...more }
}

// keysOf is what can be waited for on an object: its rows, and its place in a database cluster.
export function keysOf(obj, roles = {}) {
  if (!obj) return []
  const keys = (obj.props || []).map((p) => p.key)
  if (obj.kind === 'Pod' && !keys.includes('Restarts')) keys.push('Restarts')
  if (roles[obj.key]) keys.push('Role')
  if (Object.values(roles).some((r) => r.cluster === obj.key)) keys.push('Writer')
  return [...new Set(keys)]
}

export function TellForm({ ctx = {}, about = {}, onSaved }) {
  const all = ctx.model?.objects || []
  const objects = useMemo(() => all.filter((o) => !o.gone), [all])
  const operations = (ctx.board?.operations || []).filter((o) => !o.ended)
  const roles = ctx.model?.roles || {}
  const [f, setF] = useState(() => startOf(about, objects))
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const [said, setSaid] = useState('')
  const set = (more) => { setF((x) => ({ ...x, ...more })); setErr(''); setSaid('') }
  const obj = objects.find((o) => objectName(o) === f.object.trim())
  const keys = keysOf(obj, roles)
  const now = obj && f.key ? valueNow(obj, f.key, roles) : ''
  const spaces = ctx.board?.namespaces || []
  const canCapture = String(ctx.src || '').startsWith('live:')
  const save = async (e) => {
    e?.preventDefault()
    const spec = specOf(f, { objects, operations })
    if (spec.error) { setErr(spec.error); return }
    setBusy(true); setErr(''); setSaid('')
    try {
      const r = await k8sTellApi.add(ctx.src, spec)
      setSaid(r?.already ? 'Kept. It is so already; you are told the next time it becomes so.' : 'Kept. You will be told.')
      onSaved?.()
    } catch (x) { setErr(x.message) } finally { setBusy(false) }
  }
  return (
    <form onSubmit={save} className="space-y-3">
      <Field label="What to wait for">
        <select className={inputCls} value={f.kind} onChange={(e) => set({ kind: e.target.value, when: { property: 'is', tone: 'ok', object: 'appears' }[e.target.value] || '' })}>
          {KINDS.map((k) => <option key={k.id} value={k.id} disabled={k.id === 'operation' && !operations.length}>{k.label}{k.id === 'operation' && !operations.length ? ' (nothing is in progress)' : ''}</option>)}
        </select>
      </Field>
      {(f.kind === 'property' || f.kind === 'tone') && (
        <Field label="Object" hint="Its kind, namespace and name. A pod that is replaced under the same name still counts.">
          <input className={`${inputCls} font-mono`} list="k8s-tell-objects" value={f.object} onChange={(e) => set({ object: e.target.value })} placeholder="Pod pxc/cluster1-pxc-0" />
          <datalist id="k8s-tell-objects">{objects.slice(0, 1000).map((o) => <option key={o.key} value={objectName(o)} />)}</datalist>
        </Field>
      )}
      {f.kind === 'property' && (
        <div className="grid gap-3 sm:grid-cols-3">
          <Field label="Property" hint={now ? `Now: ${now}` : undefined}>
            <select className={inputCls} value={f.key} onChange={(e) => set({ key: e.target.value })}>
              <option value="">Pick one</option>
              {(f.key && !keys.includes(f.key) ? [f.key, ...keys] : keys).map((k) => <option key={k}>{k}</option>)}
            </select>
          </Field>
          <Field label="When it">
            <select className={inputCls} value={f.when} onChange={(e) => set({ when: e.target.value, value: e.target.value === 'not' && !f.value ? now : f.value })}>
              <option value="is">becomes</option><option value="not">is no longer</option><option value="changes">changes</option>
            </select>
          </Field>
          {f.when !== 'changes' && <Field label="Value"><input className={inputCls} value={f.value} onChange={(e) => set({ value: e.target.value })} placeholder="ready" /></Field>}
        </div>
      )}
      {f.kind === 'tone' && (
        <Field label="When it becomes"><select className={inputCls} value={f.when} onChange={(e) => set({ when: e.target.value })}><option value="ok">healthy (green)</option><option value="bad">broken (red)</option></select></Field>
      )}
      {f.kind === 'operation' && (
        <Field label="What should end">
          <select className={inputCls} value={f.operation} onChange={(e) => set({ operation: e.target.value })}>
            <option value="">Pick one</option>{operations.map((o) => <option key={o.id} value={o.id}>{o.title}</option>)}
          </select>
        </Field>
      )}
      {f.kind === 'object' && (
        <div className="grid gap-3 sm:grid-cols-2">
          <Field label="Kind of object">
            <input className={inputCls} list="k8s-tell-kinds" value={f.objKind} onChange={(e) => set({ objKind: e.target.value })} />
            <datalist id="k8s-tell-kinds">{(ctx.board?.kinds || []).map((k) => <option key={k} value={k} />)}</datalist>
          </Field>
          <Field label="When it"><select className={inputCls} value={f.when} onChange={(e) => set({ when: e.target.value })}><option value="appears">appears</option><option value="disappears">goes away</option></select></Field>
        </div>
      )}
      {(f.kind === 'restart' || f.kind === 'object') && (
        <div className="grid gap-3 sm:grid-cols-2">
          <Field label="Namespace"><select className={inputCls} value={f.namespace} onChange={(e) => set({ namespace: e.target.value })}><option value="">Any</option>{spaces.map((n) => <option key={n}>{n}</option>)}</select></Field>
          <Field label="Name" hint="Empty is any. * stands for anything."><input className={`${inputCls} font-mono`} value={f.name} onChange={(e) => set({ name: e.target.value })} placeholder="cluster1-pxc-*" /></Field>
        </div>
      )}
      <Field label="And then">
        <select className={inputCls} value={f.then} onChange={(e) => set({ then: e.target.value })}>
          <option value="">Only tell me</option>
          <option value="capture" disabled={!canCapture}>Take a capture for Operator Summary</option>
          <option value="stop">Stop keeping the recording</option>
        </select>
      </Field>
      <div className="flex flex-wrap items-center gap-3">
        {f.kind !== 'operation' && <label className="inline-flex cursor-pointer items-center gap-1.5 text-xs text-muted"><input type="checkbox" checked={f.repeat} onChange={(e) => set({ repeat: e.target.checked })} />Every time, not only once</label>}
        <Button type="submit" size="sm" className="ml-auto" disabled={busy}>{busy ? 'Keeping…' : 'Tell me'}</Button>
      </div>
      <Problem>{err}</Problem>
      {said && <p role="status" className="text-xs text-success">{said}</p>}
    </form>
  )
}

function valueNow(obj, key, roles) {
  if (key === 'Role') return roles[obj.key]?.role || ''
  if (key === 'Writer') return Object.values(roles).find((r) => r.cluster === obj.key && r.writer)?.pod || 'none'
  return obj.props?.find((p) => p.key === key)?.value || ''
}

export function TellList({ list = [], ctx = {}, onChange }) {
  const [err, setErr] = useState('')
  const alive = useRef(true)
  useEffect(() => { alive.current = true; return () => { alive.current = false } }, [])
  if (!list.length) return <p className="mt-4 border-t pt-3 text-xs text-muted">Nothing is waited for on this cluster.</p>
  const remove = async (a) => {
    setErr('')
    try { await k8sTellApi.remove(a.id) } catch (x) { if (alive.current) setErr(x.message) }
    onChange?.()
  }
  const go = (a) => { const t = Date.parse(a.firedAt); if (t) ctx.goTo?.(t) }
  const then = { capture: 'then takes a capture', stop: 'then stops keeping the recording' }
  return (
    <div className="mt-4 border-t pt-3">
      <h3 className="mb-1 text-xs font-semibold text-muted">Waited for on this cluster</h3>
      <ul className="divide-y">
        {list.map((a) => (
          <li key={a.id} className="flex items-start gap-2 py-1.5 text-[13px]">
            {isWaiting(a) ? <Icon.Bell size={13} className="mt-0.5 shrink-0 text-primary" /> : <Icon.Check size={13} className="mt-0.5 shrink-0 text-success" />}
            <div className="min-w-0 flex-1">
              <div className={`break-words ${isWaiting(a) ? 'text-fg' : 'text-muted'}`}>{a.text}</div>
              <div className="text-[11px] text-muted">
                {[isWaiting(a) ? `waiting since ${fmtDateTime(a.createdAt)}` : '', a.repeat ? 'every time' : '', then[a.then]].filter(Boolean).join(', ')}
                {a.firedAt && <button type="button" className="text-primary hover:underline" title="Show the board at that moment" onClick={() => go(a)}>{`${isWaiting(a) ? '; last ' : ''}came true ${fmtDateTime(a.firedAt)}`}</button>}
                {a.firedText && a.firedAt && <span>{` · ${a.firedText}`}</span>}
              </div>
            </div>
            <button type="button" title={isWaiting(a) ? 'Stop waiting for it' : 'Remove it from the list'} aria-label={`Remove: ${a.text}`} onClick={() => remove(a)} className="rounded p-1 text-muted hover:bg-surface2 hover:text-fg"><Icon.Trash size={13} /></button>
          </li>
        ))}
      </ul>
      <Problem>{err}</Problem>
    </div>
  )
}
