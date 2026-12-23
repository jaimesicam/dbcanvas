import { useEffect, useId, useRef, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { Button, ConfirmButton, inputCls } from '../../components/ui.jsx'
import { Panel } from '../../components/DebugPanel.jsx'
import { downloadFile } from '../../lib/sampleApi.js'
import { condProblem, exampleOf, fileOf, fnId, foldMarkers, hitsWords, lineOf, placeOf, ruleOf, shortFunc, watchId } from '../../lib/opdMarkers.js'
import RuleEditor from './RuleEditor.jsx'
import { MarkerSign, Switch, iconBtn, link, markerName } from './stepParts.jsx'

// MarkersPane lists every marker with its rule in words, and is where a rule is changed, a marker is
// put on a function or on a value, and a set is saved to a file or read from one.
export default function MarkersPane({ ctx, className = '' }) {
  const { mk, state, driving } = ctx
  const { own, sets } = foldMarkers(mk.markers.filter((m) => !['error', 'panic'].includes(m.group)))
  const total = own.length + sets.reduce((n, s) => n + s.list.length, 0)
  const [editing, setEditing] = useState('')
  const [form, setForm] = useState('') // function | value | import
  const can = mk.attached ? driving : true
  const locked = can ? undefined : 'Somebody else is driving: take over first'
  const object = ctx.stop?.pass?.object || ''
  const title = mk.attached || !total ? `Markers (${total})` : `Markers (${total}), armed when attached`
  const open = (m) => { if (fileOf(m)) ctx.goto({ file: fileOf(m), line: lineOf(m) || 1 }); else if (m.func) ctx.goto({ func: m.func }) }
  const save = async () => {
    try { downloadFile(`markers-${ctx.target?.operator || 'operator'}-${ctx.target?.operatorVer || ''}.yaml`, await ctx.api.exportMarkers()) } catch (e) { ctx.notify?.(e.message, 'danger') }
  }

  const row = (m) => (
    <li key={m.id} className={`border-b px-3 py-2 last:border-b-0 ${m.off ? 'opacity-70' : ''}`}>
      <div className="flex items-start gap-2 text-xs">
        <span className="pt-0.5" title={markerName(m, mk.attached)}><MarkerSign marker={m} attached={mk.attached} /><span className="sr-only">{markerName(m, mk.attached)}</span></span>
        <span className="min-w-0 flex-1">
          {m.watch ? <span className="break-all font-mono text-[11px] text-fg">{m.watch}</span>
            : <button type="button" onClick={() => open(m)} title={m.func || `${fileOf(m)}:${lineOf(m)}`} className="flex max-w-full text-left font-mono text-[11px] text-fg hover:underline"><Place m={m} /></button>}
          <span className="block break-words text-[11px] leading-snug text-muted">{ruleOf(m)}{m.hits ? ` · ${hitsWords(m.hits)}` : ''}{m.off ? ' · off' : ''}</span>
          {mk.attached && !m.off && m.message && <span className={`block text-[11px] leading-snug ${m.verified ? 'text-muted' : 'text-warning'}`}>{m.verified ? m.message : `Not armed: ${m.message}`}</span>}
        </span>
        <span className="flex shrink-0">
          <button type="button" className={iconBtn} disabled={!can} aria-pressed={!m.off} aria-label={`${m.off ? 'Turn on' : 'Turn off'} the marker at ${placeOf(m)}`} title={locked || (m.off ? 'Off. Turn it on' : 'On. Turn it off')} onClick={() => mk.put([{ ...m, off: !m.off }])}>{m.off ? <Icon.EyeOff size={13} /> : <Icon.Eye size={13} />}</button>
          <button type="button" className={iconBtn} aria-expanded={editing === m.id} aria-label={`Rule of the marker at ${placeOf(m)}`} title="Its rule" onClick={() => setEditing(editing === m.id ? '' : m.id)}><Icon.Pencil size={13} /></button>
          <button type="button" className={iconBtn} disabled={!can} aria-label={`Remove the marker at ${placeOf(m)}`} title={locked || 'Remove it'} onClick={() => mk.remove([m.id])}><Icon.Close size={13} /></button>
        </span>
      </div>
      {editing === m.id && <div className="mt-2 rounded-lg border p-2.5"><RuleEditor marker={m} object={object} disabled={!can} onSave={(x, old) => { mk.save(x, old); setEditing('') }} onRemove={() => { mk.remove([m.id]); setEditing('') }} onClose={() => setEditing('')} operator={ctx.target?.operator} /></div>}
    </li>
  )
  return (
    <Panel id="markers" title={title} className={`shrink-0 ${className}`} bodyClass="overflow-auto"
      action={total > 0 && <ConfirmButton size="sm" variant="ghost" className="!px-1.5 !py-0.5" confirmLabel="Remove all?" disabled={!can} title="Remove every marker" onConfirm={() => mk.clear()}>Clear all</ConfirmButton>}>
      {total === 0 && <p className="px-3 py-2.5 text-xs text-muted">Click beside a line number to stop there. Shift+click gives the marker a rule: a condition, one object, how often.</p>}
      {mk.waiting.length > 0 && <p className="border-b px-3 py-2 text-xs text-muted">{mk.waiting.length} saved from before. <button type="button" className={link} disabled={!can} onClick={mk.arm}>Arm them</button></p>}
      {own.length > 0 && <ul>{own.map(row)}</ul>}
      {sets.map((s) => <SetRow key={s.id} set={s} attached={mk.attached} onOpen={open} />)}

      <div className="border-t px-2 py-1.5">
        <Switch on={!!state?.stopOnError} disabled={!can || !mk.attached} title={!mk.attached ? 'Attach first' : locked} label="Stop when a pass returns an error" onChange={(on) => ctx.send('stopOnError', { on })} />
        <Switch on={!!state?.stopOnPanic} disabled={!can || !mk.attached} title={!mk.attached ? 'Attach first' : locked} label="Stop when the operator panics" onChange={(on) => ctx.send('stopOnPanic', { on })} />
      </div>
      <div className="flex flex-wrap gap-x-3 gap-y-1 border-t px-3 py-2">
        <button type="button" className={link} aria-expanded={form === 'function'} disabled={!can} onClick={() => setForm(form === 'function' ? '' : 'function')}>On a function…</button>
        <button type="button" className={link} aria-expanded={form === 'value'} disabled={!can} onClick={() => setForm(form === 'value' ? '' : 'value')}>When a value changes…</button>
        <button type="button" className={link} aria-expanded={form === 'import'} disabled={!can} onClick={() => setForm(form === 'import' ? '' : 'import')}>Import…</button>
        <button type="button" className={link} disabled={!total} title={total ? 'Save them as a YAML file' : 'There is no marker to export'} onClick={save}>Export</button>
      </div>
      {form === 'function' && <FunctionForm ctx={ctx} onClose={() => setForm('')} />}
      {form === 'value' && <ValueForm ctx={ctx} onClose={() => setForm('')} />}
      {form === 'import' && <ImportForm ctx={ctx} onClose={() => setForm('')} />}
    </Panel>
  )
}

// Place is where the marker is. In a narrow column the name of the file is cut, not the line.
function Place({ m }) {
  const [, name, line] = /^(.*?)(:\d+)?$/.exec(placeOf(m))
  return <><span className="min-w-0 truncate">{name}</span>{line && <span className="shrink-0">{line}</span>}</>
}

function SetRow({ set, attached, onOpen }) {
  const [open, setOpen] = useState(false)
  const bad = attached ? set.list.filter((m) => !m.verified && !m.off).length : 0
  return (
    <div className="border-t text-xs first:border-t-0">
      <button type="button" aria-expanded={open} onClick={() => setOpen(!open)} className="flex w-full items-center gap-2 px-3 py-2 text-left hover:bg-surface2">
        <Icon.Chevron size={11} style={{ transform: open ? 'none' : 'rotate(-90deg)' }} />
        <span className="min-w-0 flex-1"><span className="text-fg">{set.label}</span><span className="block text-[11px] text-muted">{set.list.length} {set.list.length === 1 ? 'marker' : 'markers'}, switched as a set{bad ? `, ${bad} could not be placed` : ''}</span></span>
      </button>
      {open && <ul className="pb-1.5">{set.list.map((m) => <li key={m.id}><button type="button" onClick={() => onOpen(m)} className="flex w-full items-center gap-2 px-3 py-0.5 pl-8 text-left text-[11px] text-muted hover:text-fg"><MarkerSign marker={m} attached={attached} /><span className="min-w-0 flex-1 truncate font-mono" title={m.message || m.func}>{placeOf(m)}{m.return ? ' at its return' : ''}</span><span className="shrink-0">{hitsWords(m.hits)}</span></button></li>)}</ul>}
    </div>
  )
}

const Form = ({ children, onSubmit, onClose, name }) => (
  <form aria-label={name} className="space-y-2 border-t px-3 py-2.5 text-xs" onSubmit={(e) => { e.preventDefault(); onSubmit() }} onKeyDown={(e) => { if (e.key === 'Escape') { e.stopPropagation(); onClose() } }}>{children}</form>
)

// FunctionForm puts a stop on a function by name; what is typed is looked up in the source.
function FunctionForm({ ctx, onClose }) {
  const id = useId()
  const [q, setQ] = useState('')
  const [pick, setPick] = useState(null)
  const [list, setList] = useState([])
  const first = useRef(null)
  useEffect(() => { first.current?.focus() }, [])
  useEffect(() => {
    if (q.trim().length < 2 || pick?.spec === q) { setList([]); return undefined }
    let on = true
    const t = setTimeout(() => ctx.api.funcs(q.trim()).then((r) => { if (on) setList((r?.funcs || r?.matches || (Array.isArray(r) ? r : [])).slice(0, 8)) }, () => { if (on) setList([]) }), 200)
    return () => { on = false; clearTimeout(t) }
  }, [q, pick, ctx.api])
  const spec = pick?.spec === q ? q : q.trim()
  const add = (ret) => { if (spec) { ctx.mk.put([{ id: fnId(spec, ret), kind: 'stop', func: spec, return: ret }]); onClose() } }
  return (
    <Form name="A marker on a function" onSubmit={() => add(false)} onClose={onClose}>
      <label htmlFor={id} className="block font-medium text-fg">Stop at a function</label>
      <input ref={first} id={id} className={`${inputCls} py-1 text-xs w-full font-mono`} spellCheck={false} autoComplete="off" value={q} onChange={(e) => setQ(e.target.value)} placeholder="smartUpdate" />
      {list.length > 0 && <ul className="rounded-lg border">{list.map((f) => <li key={f.spec}><button type="button" className="block w-full truncate px-2 py-1 text-left font-mono text-[11px] text-fg hover:bg-surface2" title={`${f.spec}\n${f.file}:${f.line}`} onClick={() => { setPick(f); setQ(f.spec) }}>{shortFunc(f.spec)} <span className="text-muted">{f.file}</span></button></li>)}</ul>}
      <div className="flex flex-wrap gap-1.5"><Button type="submit" size="sm" disabled={!spec}>When it starts</Button><Button type="button" size="sm" variant="outline" disabled={!spec} onClick={() => add(true)}>When it returns</Button><Button type="button" size="sm" variant="ghost" onClick={onClose}>Cancel</Button></div>
    </Form>
  )
}

// ValueForm stops the operator when something is written to a value. The debugger can only watch a value
// that exists, so it is offered while stopped, for a variable of the selected function.
function ValueForm({ ctx, onClose }) {
  const id = useId()
  const [expr, setExpr] = useState('')
  const wrong = condProblem(expr)
  const first = useRef(null)
  useEffect(() => { first.current?.focus() }, [])
  const e = expr.trim()
  return (
    <Form name="Stop when a value changes" onSubmit={() => { if (e && !wrong && ctx.live) { ctx.mk.put([{ id: watchId(e), kind: 'stop', watch: e, frame: ctx.frame, label: `${e} changes` }]).then((ok) => { if (ok) onClose() }) } }} onClose={onClose}>
      <label htmlFor={id} className="block font-medium text-fg">Stop when this value changes</label>
      <input ref={first} id={id} className={`${inputCls} py-1 text-xs w-full font-mono`} spellCheck={false} autoComplete="off" disabled={!ctx.live} value={expr} onChange={(x) => setExpr(x.target.value)} placeholder={exampleOf(ctx.target?.operator).value} />
      <p className={`text-[11px] leading-snug ${wrong ? 'text-danger' : 'text-muted'}`}>{wrong || (ctx.live ? 'A variable of the selected function. It is watched until that function returns. The processor can watch a few at a time, of 8 bytes at most: a number, a pointer, a yes or no.' : 'Stop the operator first, in a function that has the value.')}</p>
      <div className="flex gap-1.5"><Button type="submit" size="sm" disabled={!e || !!wrong || !ctx.live}>Set it</Button><Button type="button" size="sm" variant="ghost" onClick={onClose}>Cancel</Button></div>
    </Form>
  )
}

function ImportForm({ ctx, onClose }) {
  const id = useId()
  const [text, setText] = useState('')
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const read = async () => {
    setBusy(true); setErr('')
    try {
      const r = await ctx.api.importMarkers(text)
      // The session takes them by itself; without one they are kept here until it is attached.
      if (r?.markers?.length && !ctx.mk.attached) await ctx.mk.put(r.markers)
      ctx.notify?.(r?.says || (r?.markers ? `${r.markers.length} ${r.markers.length === 1 ? 'marker' : 'markers'} read.` : 'The markers were read.'), r?.skipped?.length ? 'warn' : 'ok')
      onClose()
    } catch (e) { setErr(e.message) } finally { setBusy(false) }
  }
  return (
    <Form name="Import markers" onSubmit={read} onClose={onClose}>
      <label htmlFor={id} className="block font-medium text-fg">Markers as YAML</label>
      <textarea id={id} rows={5} className={`${inputCls} py-1 text-xs w-full resize-y font-mono`} spellCheck={false} value={text} onChange={(e) => setText(e.target.value)} />
      <input type="file" accept=".yaml,.yml,.txt" aria-label="Or a file" className="block w-full text-[11px] text-muted" onChange={(e) => { const f = e.target.files?.[0]; if (f) f.text().then(setText) }} />
      {err && <p role="alert" className="text-danger">{err}</p>}
      <div className="flex gap-1.5"><Button type="submit" size="sm" disabled={!text.trim() || busy}>{busy ? 'Reading…' : 'Import'}</Button><Button type="button" size="sm" variant="ghost" onClick={onClose}>Cancel</Button></div>
    </Form>
  )
}

// SkipList is what Step into passes over: a function whose name matches a pattern is run, not entered.
export function SkipList({ ctx }) {
  const id = useId()
  const now = ctx.state?.skip || []
  const [text, setText] = useState(null)
  const can = ctx.mk.attached && ctx.driving
  const list = (text ?? '').split('\n').map((s) => s.trim()).filter(Boolean)
  const defaults = async () => { try { const r = await ctx.api.skipList(); setText((r?.patterns || r?.skip || (Array.isArray(r) ? r : [])).join('\n')) } catch (e) { ctx.notify?.(e.message, 'danger') } }
  return (
    <Panel id="skip" title={`Step into skips (${now.length})`} className="shrink-0" bodyClass="overflow-auto px-3 py-2.5 text-xs"
      action={text === null ? <button type="button" className={link} disabled={!can} title={can ? undefined : 'Attach and drive first'} onClick={() => setText(now.join('\n'))}>Change</button> : null}>
      {text === null ? (now.length ? <ul className="flex flex-wrap gap-1">{now.map((p) => <li key={p} className="rounded bg-surface2 px-1.5 font-mono text-[11px] text-muted">{p}</li>)}</ul>
        : <p className="text-muted">Nothing is skipped: Into enters every function, logging and error wrapping too.</p>) : (
        <form className="space-y-2" onSubmit={(e) => { e.preventDefault(); ctx.send('skip', { patterns: list }).then(() => setText(null)) }}>
          <label htmlFor={id} className="block text-muted">One pattern a line. A function whose name contains it is run, not entered.</label>
          <textarea id={id} rows={6} className={`${inputCls} py-1 text-xs w-full resize-y font-mono`} spellCheck={false} value={text} onChange={(e) => setText(e.target.value)} />
          <div className="flex flex-wrap gap-1.5"><Button type="submit" size="sm">Save</Button><Button type="button" size="sm" variant="outline" onClick={defaults}>The usual ones</Button><Button type="button" size="sm" variant="ghost" onClick={() => setText(null)}>Cancel</Button></div>
        </form>
      )}
    </Panel>
  )
}
