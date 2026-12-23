import { useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { inputCls } from '../../components/ui.jsx'
import { copyText } from '../../lib/dbxApi.js'
import { DOTS, addressOf, draftOf, editOf, edits, goLiteral, kidsOf, noteEdit, noteUndo, objectName, subscribeEdits, textOfReply, toLoad, treeRows, watchMarker } from '../../lib/opdValues.js'
import { Menu, MenuRule, menuItem } from '../k8s/Menu.jsx'

// ValueRow.jsx: one value on one line, and the tree the lines stand in. The Values pane and the
// Watches draw with it.
//   ValueTree   Props: { ctx, roots, stamp, frame, live, label, empty, onYaml, onCompare, extra }
//   default     ValueRow, one line

const ring = 'focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary/50'
export const iconBtn = `shrink-0 rounded p-0.5 text-muted hover:bg-surface2 hover:text-fg disabled:opacity-40 ${ring}`
const linkBtn = `shrink-0 rounded text-primary hover:underline disabled:opacity-50 ${ring}`
const LONG = 160

export const useEdits = () => useSyncExternalStore(subscribeEdits, edits, edits)
export const editKey = (ctx) => `${ctx?.src || ''}|${ctx?.state?.stop?.n || 0}`
// undoLast writes back the value that was there before the last change.
export const undoLast = (ctx) => ctx.call('undo', {}).then(noteUndo)

// useKids keeps which rows are open and what was read under them. The open rows stay open from one
// stop to the next and are read again there; the references of an earlier stop are not used again.
export function useKids({ ctx, stamp, live, keep }) {
  const [open, setOpen] = useState(() => new Set())
  const [asGo, setAsGo] = useState(() => new Set())
  const own = useRef(new Map())
  const store = keep || own.current
  const [, draw] = useState(0)
  const kids = store.get(stamp) || EMPTY
  const now = useRef({ stamp })
  now.current = { stamp }
  const put = useCallback((at, key, value) => {
    const m = new Map(store.get(at) || [])
    m.set(key, value)
    store.set(at, m)
    if (now.current.stamp === at) draw((n) => n + 1)
  }, [store])
  const load = useCallback((key, v, from = 0) => {
    const at = stamp
    const had = from ? store.get(at)?.get(key)?.list || v.kids || [] : []
    put(at, key, { list: had, more: 0, loading: true })
    return ctx.call('children', { ref: v.ref, from })
      .then((r) => { const k = kidsOf(r); put(at, key, { list: [...had, ...k.list], more: k.more }) })
      .catch((e) => put(at, key, { list: had, more: from ? v.more || 0 : 0, err: e.message }))
  }, [ctx, stamp, put, store])
  const forget = useCallback(() => { store.delete(stamp); draw((n) => n + 1) }, [stamp, store])
  const toggle = useCallback((key, on) => setOpen((p) => { const n = new Set(p); if (on ?? !n.has(key)) n.add(key); else n.delete(key); return n }), [])
  const toggleGo = useCallback((key) => setAsGo((p) => { const n = new Set(p); if (n.has(key)) n.delete(key); else n.add(key); return n }), [])
  const rowsOf = useCallback((roots) => treeRows(roots, { open, kids, asGo }), [open, kids, asGo])
  const want = useCallback((rows) => { if (live) for (const r of toLoad(rows, kids, asGo)) load(r.key, r.v) }, [live, kids, asGo, load])
  return { open, kids, asGo, load, forget, toggle, toggleGo, rowsOf, want }
}
const EMPTY = new Map()

export function ValueTree({ ctx, roots, stamp, frame, live, label, empty, onYaml, onCompare, onWatch, tree: given, rows: flat, extra }) {
  const mine = useKids({ ctx, stamp, live })
  const tree = given || mine
  const treeList = useMemo(() => tree.rowsOf(roots), [tree, roots])
  const rows = flat || treeList
  useEffect(() => { if (!flat) tree.want(treeList) }) // what is open and was not read at this stop
  const [at, setAt] = useState('')
  const box = useRef(null)
  const cur = rows.some((r) => r.key === at) ? at : rows.find((r) => r.type !== 'group')?.key || ''
  const go = (key) => { if (!key) return; setAt(key); requestAnimationFrame(() => [...(box.current?.querySelectorAll('[data-row]') || [])].find((x) => x.dataset.row === key)?.focus()) }
  const onKey = (e) => {
    if (e.target.dataset?.row === undefined || e.ctrlKey || e.metaKey || e.altKey) return // a button or a box inside the row has the key
    const list = rows.filter((r) => r.type !== 'group' && r.type !== 'note')
    const i = list.findIndex((r) => r.key === cur)
    const r = list[i]
    if (!r) return
    const act = {
      ArrowDown: () => go(list[i + 1]?.key), ArrowUp: () => go(list[i - 1]?.key), Home: () => go(list[0]?.key), End: () => go(list[list.length - 1]?.key),
      ArrowRight: () => { if (r.can && !r.open && !flat) tree.toggle(r.key, true); else go(list[i + 1]?.parentKey === r.key ? list[i + 1].key : '') },
      ArrowLeft: () => { if (r.open && !flat) tree.toggle(r.key, false); else go(r.parentKey) },
    }[e.key]
    if (!act) return
    e.preventDefault(); e.stopPropagation(); act()
  }
  if (!rows.length) return empty ? <p className="px-3 py-2 text-xs text-muted">{empty}</p> : null
  return (
    <div ref={box} role={flat ? 'list' : 'tree'} aria-label={label} onKeyDown={onKey} className={`py-1 text-[11px] leading-[19px] ${live ? '' : 'text-muted'}`}>
      {rows.map((r) => {
        const pad = { paddingLeft: 12 + r.depth * 12 }
        if (r.type === 'group') return <div key={r.key} role="presentation" className="px-3 pt-1 text-[11px] text-muted">{r.label}{r.n ? '' : ': none'}</div>
        if (r.type === 'note') return <div key={r.key} role="presentation" style={pad} className={r.bad ? 'pr-3 text-danger' : 'pr-3 text-muted'}>{r.wants && !live ? 'Not read before the operator went on.' : r.text}</div>
        if (r.type === 'table') return <div key={r.key} role="presentation" style={pad} className="pr-3"><RowsTable rows={r.v.rows} name={r.v.name} /></div>
        if (r.type === 'more') {
          return (
            <div key={r.key} role="treeitem" aria-level={r.depth + 1} style={pad} data-row={r.key} tabIndex={r.key === cur ? 0 : -1} onFocus={() => setAt(r.key)} className={`pr-3 ${ring}`}>
              <button type="button" className={linkBtn} disabled={!live || r.loading} tabIndex={r.key === cur ? 0 : -1} onClick={() => tree.load(r.of, r.v, r.from)}
                title={live ? undefined : 'They were not read at that stop.'}>{r.loading ? 'Reading…' : `Show more (${r.n} not read yet)`}</button>
            </div>
          )
        }
        return (
          <ValueRow key={r.key} r={r} ctx={ctx} frame={frame} live={live} flat={!!flat} active={r.key === cur} pad={pad} onFocus={() => setAt(r.key)}
            onToggle={() => tree.toggle(r.key)} asGo={tree.asGo.has(r.key)} onGo={() => { tree.toggleGo(r.key); tree.toggle(r.key, true) }}
            onYaml={onYaml} onCompare={onCompare} onWatch={onWatch} extra={extra?.(r)} />
        )
      })}
    </div>
  )
}

// RowsTable is a value read as a table: the conditions of an object.
export function RowsTable({ rows, name }) {
  const [head = [], ...body] = rows || []
  return (
    <div className="my-1 overflow-x-auto rounded-lg border">
      <table className="w-full border-collapse text-[11px]">
        <caption className="sr-only">{name}</caption>
        <thead><tr>{head.map((h, i) => <th key={i} scope="col" className="whitespace-nowrap border-b bg-surface2/60 px-2 py-0.5 text-left font-medium text-muted">{h}</th>)}</tr></thead>
        <tbody>{body.map((r, i) => <tr key={i} className="align-top">{r.map((c, j) => <td key={j} className={`px-2 py-0.5 ${j === r.length - 1 ? 'break-words' : 'whitespace-nowrap'} ${j ? '' : 'font-medium'}`}>{c}</td>)}</tr>)}</tbody>
      </table>
    </div>
  )
}

export default function ValueRow({ r, ctx = {}, frame, live, flat, active, pad, onFocus, onToggle, asGo, onGo, onYaml, onCompare, onWatch, extra }) {
  const { v } = r
  const [menu, setMenu] = useState(null)
  const [editing, setEditing] = useState(false)
  const [shown, setShown] = useState(null) // a revealed secret, or a long text in full
  const [raw, setRaw] = useState(false)
  const [err, setErr] = useState('')
  const [wide, setWide] = useState(false)
  const row = useRef(null)
  // What was revealed belongs to the value it was asked of.
  useEffect(() => { setShown(null); setErr(''); setEditing(false) }, [v])
  const run = async (f) => { setErr(''); try { await f() } catch (e) { setErr(e.message) } }
  // Results without a name of their own are ~r0, ~r1 to the compiler.
  const name = (flat ? r.path : v.name)?.replace(/^~r(\d+)/, (_, n) => `result ${Number(n) + 1}`)
  const can = r.can && !flat
  const text = shown ?? (v.secret ? DOTS : v.text)
  const long = !r.can && String(text).length > LONG && !wide
  const edit = editOf(useEdits(), editKey(ctx), v.expr)
  const editable = live && v.edit && !v.secret && ctx.driving !== false
  const back = () => row.current?.focus()
  const copy = (as) => run(async () => {
    const t = textOfReply(await ctx.call('copy', { ...addressOf(v, frame), as }))
    if ((await copyText(t)) === false) throw new Error('The browser did not allow copying.')
    ctx.notify?.(`Copied ${name} as ${{ go: 'a Go literal', json: 'JSON', yaml: 'YAML' }[as]}.`)
  })
  const reveal = () => run(async () => setShown(textOfReply(await ctx.call('reveal', addressOf(v, frame)))))
  const tab = active ? 0 : -1
  return (
    <div ref={row} role={flat ? 'listitem' : 'treeitem'} aria-level={flat ? undefined : r.depth + 1} aria-expanded={can ? r.open : undefined} data-row={r.key} data-value={v.name} data-changed={v.changed ? 1 : undefined}
      tabIndex={tab} onFocus={(e) => { if (e.target === row.current) onFocus?.() }} style={pad}
      onContextMenu={(e) => { e.preventDefault(); setMenu({ x: e.clientX, y: e.clientY }) }}
      onKeyDown={(e) => {
        if (e.target !== row.current) return
        if (e.key === 'Enter' && !e.ctrlKey && !e.metaKey) { e.preventDefault(); e.stopPropagation(); if (editable) setEditing(true); else if (can) onToggle(); else setWide(!wide) }
        if (e.key === 'ContextMenu' || (e.shiftKey && e.key === 'F10')) { e.preventDefault(); e.stopPropagation(); const b = row.current.getBoundingClientRect(); setMenu({ x: b.left + 40, y: b.bottom }) }
      }}
      className={`group/val pr-2 ${v.changed ? 'bg-primary/10' : 'hover:bg-surface2/60'} ${ring}`}>
      <div className="flex items-start gap-1">
        {can ? (
          <button type="button" tabIndex={-1} aria-label={`${r.open ? 'Close' : 'Open'} ${name}`} onClick={onToggle} className="mt-[3px] shrink-0 rounded text-muted hover:text-fg">
            <Icon.Chevron size={12} className={`transition-transform ${r.open ? '' : '-rotate-90'}`} />
          </button>
        ) : <span aria-hidden="true" className="w-3 shrink-0" />}
        <span className={`max-w-[45%] shrink-0 break-words font-mono ${live ? 'text-fg' : ''} ${v.shadowed ? 'line-through' : ''}`} title={`${name}: ${v.type}${v.shadowed ? '. Another one of this name hides it.' : ''}`}>{name}</span>
        {editing ? <EditBox v={v} onDone={() => { setEditing(false); back() }}
          onSet={(value) => ctx.call('set', { ref: v.ref || 0, name: v.expr, value, expr: v.expr, frame }).then((x) => noteEdit(editKey(ctx), v.expr, x?.edited || v.raw || v.text))} /> : (
          <>
            <span className={`min-w-0 flex-1 font-mono text-muted ${r.can && !wide ? 'truncate' : 'whitespace-pre-wrap break-all'}`} title={r.can ? `${text}\n${v.type}` : v.type} data-secret={v.secret || undefined}
              onDoubleClick={() => { if (editable) setEditing(true) }}>
              {long ? `${String(text).slice(0, LONG)}…` : text === '' ? <span className="italic">empty</span> : text}
              {long && <button type="button" tabIndex={tab} className={`${linkBtn} ml-1`} onClick={() => setWide(true)}>show all</button>}
              {!r.can && !v.secret && v.more > 0 && shown === null && live && <button type="button" tabIndex={tab} className={`${linkBtn} ml-1`} onClick={() => run(async () => { setShown(textOfReply(await ctx.call('copy', { ...addressOf(v, frame), as: 'go' }))); setWide(true) })}>{`read the other ${v.more}`}</button>}
              {v.changed && !r.can && <Changed was={v.was} secret={v.secret} />}
              {live && edit && <span className="ml-1.5 font-sans text-warning">{`edited, it was ${edit.was}`}</span>}
            </span>
            {v.changed && r.can && <span className="shrink-0 font-sans text-primary"><span aria-hidden="true">△ </span>changed</span>}
            {v.secret && (shown === null
              ? <button type="button" tabIndex={tab} className={linkBtn} disabled={!live} onClick={reveal} title={live ? 'Shows it here. The session log says who revealed it.' : 'It can be revealed only while the operator is stopped here.'}>Reveal</button>
              : <button type="button" tabIndex={tab} className={linkBtn} onClick={() => setShown(null)}>Hide</button>)}
            {live && edit?.last && ctx.state?.canUndo && ctx.driving !== false && <button type="button" tabIndex={tab} className={linkBtn} title="Writes the old value back" onClick={() => run(() => undoLast(ctx))}>Undo</button>}
            {extra}
            {editable && <button type="button" tabIndex={tab} aria-label={`Change ${name}`} title="Change it (Enter)" onClick={() => setEditing(true)} className={`${iconBtn} ${active ? '' : 'opacity-0 group-hover/val:opacity-100'}`}><Icon.Pencil size={12} /></button>}
            <button type="button" tabIndex={tab} aria-label={`More for ${name}`} aria-haspopup="menu" title="Copy, watch, compare (Shift+F10)" onClick={(e) => { const b = e.currentTarget.getBoundingClientRect(); setMenu({ x: b.right - 210, y: b.bottom + 2 }) }}
              className={`${iconBtn} font-sans leading-none ${active || menu ? '' : 'opacity-0 group-hover/val:opacity-100'}`}><span aria-hidden="true" className="px-0.5 text-xs font-semibold">⋯</span></button>
          </>
        )}
      </div>
      {raw && v.raw && <div className="ml-4 whitespace-pre-wrap break-all rounded bg-surface2 px-2 py-0.5 font-mono text-[11px] text-muted"><span className="font-sans">As Go has it: </span>{v.secret && shown === null ? DOTS : v.raw}</div>}
      {err && <div role="alert" className="ml-4 text-danger">{err}</div>}
      {menu && (
        <Menu x={menu.x} y={menu.y} label={`What to do with ${name}`} onClose={() => setMenu(null)}>
          <ValueMenu v={v} name={name} live={live} raw={raw} asGo={asGo} editable={editable} driving={ctx.driving !== false} pick={(f) => () => { setMenu(null); f() }}
            act={{ edit: () => setEditing(true), raw: () => setRaw(!raw), go: onGo, copy, reveal,
              watch: onWatch && (() => onWatch(v.expr, v)), stop: () => run(async () => { await ctx.call('markers', { set: [watchMarker(v.expr, name, frame)] }); ctx.notify?.(`The operator stops when ${name} changes, while the function that holds it has not returned.`) }),
              yaml: onYaml && (() => onYaml(v)), compare: onCompare && (() => onCompare(v)) }} />
        </Menu>
      )}
    </div>
  )
}

// Changed says what a value was at the previous stop. The tint is not the only sign of it.
function Changed({ was, secret }) {
  return (
    <span className="ml-1.5 font-sans text-primary">
      <span aria-hidden="true">△ </span>{secret ? 'changed' : was ? <>was <span className="font-mono">{String(was).length > 80 ? `${String(was).slice(0, 80)}…` : was}</span></> : 'changed'}
    </span>
  )
}

// ValueMenu is what can be done with one value. Rows that cannot work now say why.
export function ValueMenu({ v, name, live, raw, asGo, editable, driving = true, act, pick }) {
  const item = (label, f, { why = '', icon = 'Arrow', title } = {}) => {
    const I = Icon[icon]
    return <button type="button" role="menuitem" className={menuItem} disabled={!!why} title={why || title} onClick={pick(f)}><I size={14} className="shrink-0" /><span className="min-w-0"><span className="block truncate">{label}</span>{why && <span className="block text-[11px] text-muted">{why}</span>}</span></button>
  }
  const gone = live ? '' : 'Only while the operator is stopped here.'
  const unnamed = v.expr ? '' : 'The compiler made this value and it has no name.'
  return (
    <>
      <div className="px-2.5 pb-0.5 pt-1 text-[11px] text-muted"><span className="break-all font-mono text-fg">{name}</span><span className="block break-all">{v.type}</span></div>
      <MenuRule />
      {v.edit && item('Change it…', act.edit, { icon: 'Pencil', why: gone || (v.secret ? 'It is a secret. Change it in the cluster.' : '') || (driving ? '' : 'Somebody else is driving.') || (editable ? '' : gone) })}
      {act.watch && item('Watch this value', act.watch, { icon: 'Eye', why: unnamed, title: 'Reads it again at every stop.' })}
      {item('Stop when it changes', act.stop, { icon: 'Bug', why: gone || unnamed || (driving ? '' : 'Somebody else is driving.'), title: 'The processor watches the memory it is in, while its function runs.' })}
      {v.object && act.compare && item('Compare with the cluster', act.compare, { icon: 'Both', why: gone, title: `This copy of ${objectName(v.object)} against the API server's now.` })}
      {act.yaml && (v.object || v.ref > 0) && item('Read as YAML', act.yaml, { icon: 'Text', why: gone })}
      {v.raw && item(raw ? 'Hide what Go has' : 'Show what Go has', act.raw, { icon: 'Code' })}
      {v.rows?.length > 0 && v.ref > 0 && item(asGo ? 'Open as a table' : 'Open as Go values', act.go, { icon: 'Table' })}
      {v.secret && item('Reveal', act.reveal, { icon: 'Eye', why: gone, title: 'The session log says who revealed it.' })}
      <MenuRule />
      {item('Copy as YAML', () => act.copy('yaml'), { icon: 'Copy', why: gone })}
      {item('Copy as JSON', () => act.copy('json'), { icon: 'Copy', why: gone })}
      {item('Copy as a Go literal', () => act.copy('go'), { icon: 'Copy', why: gone })}
    </>
  )
}

// EditBox writes a value: the Go literal that will be sent is shown under it before it is.
export function EditBox({ v, onSet, onDone, start }) {
  const [draft, setDraft] = useState(() => start ?? draftOf(v))
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const lit = goLiteral(v, draft)
  const save = async () => {
    if (busy || lit.error) return
    setBusy(true); setErr('')
    try { await onSet(lit.literal); onDone(true) } catch (e) { setErr(e.message); setBusy(false) }
  }
  return (
    <span className="min-w-0 flex-1">
      <span className="flex items-center gap-1">
        <input autoFocus aria-label={`New value of ${v.name}`} aria-invalid={!!lit.error} spellCheck={false} disabled={busy} value={draft} onChange={(e) => setDraft(e.target.value)}
          onFocus={(e) => e.target.select()} onKeyDown={(e) => { e.stopPropagation(); if (e.key === 'Enter') { e.preventDefault(); save() } if (e.key === 'Escape') { e.preventDefault(); onDone(false) } }}
          className={`${inputCls} min-w-0 flex-1 px-1.5 py-0.5 font-mono text-[11px]`} />
        <button type="button" aria-label="Write it" title="Write it (Enter)" disabled={busy || !!lit.error} onClick={save} className={iconBtn}><Icon.Check size={13} /></button>
        <button type="button" aria-label="Leave it as it is" title="Leave it as it is (Esc)" onClick={() => onDone(false)} className={iconBtn}><Icon.Close size={13} /></button>
      </span>
      <span className="block text-muted" aria-live="polite">
        {lit.error ? <span className="text-warning">{lit.error}</span> : <>Writes <span className="break-all font-mono text-fg">{lit.literal}</span>{lit.says && ` ${lit.says}`}</>}
      </span>
      {err && <span role="alert" className="block text-danger">{err}</span>}
    </span>
  )
}
