import { useCallback, useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Icon } from '../../components/Icons.jsx'
import { itemKey, itemName, refText, stackWith } from '../../lib/opsFind.js'
import FileDrawer from './FileDrawer.jsx'
import ObjectDrawer from './ObjectDrawer.jsx'
import { Guard } from './bits.jsx'

// Drawer: an object or a file beside the page, which keeps its place and can still be used.
//   { ctx, item, onClose }   item: { type: 'object', obj } or { type: 'file', path, line }
//
// What is opened from within comes on top (an object, then the file it is written in) and Back returns to
// what was there, as it was left: those below stay mounted. The page holds only the top one, in its
// address, so the browser's Back does the same.

const WIDE = 'dbcanvas.opsum.drawer.wide'
const readWide = () => { try { return localStorage.getItem(WIDE) === '1' } catch { return false } }
const btn = 'inline-flex h-7 items-center gap-1 rounded-lg px-1.5 text-xs text-muted hover:bg-surface2 hover:text-fg'

export function DrawerBody({ ctx, stack, wide, onWide, onBack, onClose, boxRef }) {
  const top = stack[stack.length - 1], under = stack[stack.length - 2]
  const name = top.type === 'file' ? `File ${top.path}` : refText(top.obj)
  return (
    <aside ref={boxRef} tabIndex={-1} aria-label={name} className={`fixed inset-y-0 right-0 z-[55] flex flex-col border-l bg-surface text-sm text-fg shadow-2xl outline-none ${wide ? 'w-[min(1240px,96vw)]' : 'w-[min(720px,100vw)]'}`}>
      <div className="flex h-10 shrink-0 items-center gap-1 border-b px-2">
        {under && <button type="button" className={`${btn} min-w-0`} title={`Back to ${under.type === 'file' ? under.path : refText(under.obj)}`} onClick={onBack}><Icon.ArrowLeft size={14} aria-hidden="true" className="shrink-0" /><span className="truncate">Back to {itemName(under)}</span></button>}
        <span className="flex-1" />
        <button type="button" className={btn} aria-pressed={wide} title={wide ? 'Make it narrow again' : 'Make it wide'} aria-label={wide ? 'Make it narrow again' : 'Make it wide'} onClick={onWide}>{wide ? <Icon.Minimize size={14} aria-hidden="true" /> : <Icon.Maximize size={14} aria-hidden="true" />}</button>
        <button type="button" className={btn} title="Close (Esc)" aria-label="Close" onClick={onClose}><Icon.Close size={14} aria-hidden="true" /></button>
      </div>
      <div className="relative min-h-0 flex-1">
        {stack.map((i, at) => {
          const on = at === stack.length - 1
          // invisible keeps the place of what scrolls; inert keeps the keyboard out.
          return (
            <div key={`${at}|${itemKey(i)}`} inert={!on} aria-hidden={!on || undefined} className={`absolute inset-0 bg-surface ${on ? '' : 'invisible'}`}>
              <Guard>{i.type === 'file' ? <FileDrawer ctx={ctx} path={i.path} line={i.line} n={i.n} /> : <ObjectDrawer ctx={ctx} obj={i.obj} n={i.n} />}</Guard>
            </div>
          )
        })}
      </div>
    </aside>
  )
}

export default function Drawer({ ctx, item, onClose }) {
  const [stack, setStack] = useState(() => stackWith([], item))
  const last = useRef(item)
  // Drawn at once with the new item on top: what the page says and what is shown never differ.
  const same = last.current === item || (itemKey(last.current) === itemKey(item) && last.current.line === item.line && last.current.obj?.container === item.obj?.container && last.current.at === item.at)
  const now = same ? stack : stackWith(stack, item)
  useEffect(() => { if (!same) { last.current = item; setStack(now) } }) // eslint-disable-line react-hooks/exhaustive-deps
  const [wide, setWide] = useState(readWide)
  const box = useRef(null)
  const from = useRef(null)
  useEffect(() => {
    from.current = document.activeElement
    box.current?.focus({ preventScroll: true })
    return () => { if (from.current?.isConnected) from.current.focus?.({ preventScroll: true }) }
  }, [])
  const top = itemKey(item)
  useEffect(() => { if (box.current && !box.current.contains(document.activeElement)) box.current.focus({ preventScroll: true }) }, [top])
  const back = useCallback(() => {
    const u = now[now.length - 2]
    if (!u) return
    if (u.type === 'file') ctx.openFile(u.path, u.line); else ctx.openObject(u.obj)
  }, [now, ctx])
  const onWide = () => setWide((w) => { try { localStorage.setItem(WIDE, w ? '0' : '1') } catch { /* private mode */ } return !w })
  const body = <DrawerBody ctx={ctx} stack={now} wide={wide} onWide={onWide} onBack={back} onClose={onClose} boxRef={box} />
  return typeof document === 'undefined' ? body : createPortal(body, document.body)
}
