// What floats over the editor: the completion list and the card of a hovered name. Both are drawn
// in the page's body, because the editor's pane is short and clips what leaves it.
import { useEffect, useRef } from 'react'
import { createPortal } from 'react-dom'
import { Icon } from '../../Icons.jsx'
import { fmtBytes, fmtNumber } from '../../../lib/dbxApi.js'

const KIND = {
  table: ['T', 'text-info', 'table'], view: ['V', 'text-info', 'view'], column: ['C', 'text-success', 'column'], keyword: ['K', 'text-muted', 'keyword'],
  function: ['ƒ', 'text-accent', 'function'], database: ['D', 'text-primary', 'database'], schema: ['S', 'text-primary', 'schema'], variable: ['@', 'text-warning', 'variable'],
  status: ['#', 'text-warning', 'status value'], command: ['K', 'text-primary', 'command'], key: ['k', 'text-success', 'key'],
  snippet: ['+', 'text-accent', 'snippet'], check: ['✓', 'text-success', 'check'], saved: ['★', 'text-warning', 'saved query'],
}

// place keeps a box of a known size on the screen, under the point or over it.
function place({ x, y, line }, w, h) {
  const below = y + line + h < innerHeight || y < h
  return { left: Math.max(4, Math.min(x, innerWidth - w - 8)), ...(below ? { top: y + line } : { bottom: innerHeight - y }) }
}

export function CompletionList({ items, index, at, onPick, id }) {
  const cur = useRef(null)
  useEffect(() => { if (cur.current) cur.current.scrollIntoView({ block: 'nearest' }) }, [index])
  const h = Math.min(items.length, 9) * 24 + 8
  return createPortal(
    <ul id={id} role="listbox" aria-label="Completions" style={place(at, 380, h)}
      className="fixed z-50 max-h-[224px] w-[380px] max-w-[calc(100vw-16px)] overflow-auto rounded-lg border bg-surface p-1 text-xs shadow-xl">
      {items.map((o, i) => {
        const [mark, tone, what] = KIND[o.kind] || KIND.keyword
        return (
          <li key={`${o.kind}${o.label}`} id={`${id}-${i}`} role="option" aria-selected={i === index} title={['snippet', 'check', 'saved'].includes(o.kind) ? o.insert : undefined} ref={i === index ? cur : null}
            onMouseDown={(e) => { e.preventDefault(); onPick(o) }}
            className={`flex h-6 cursor-pointer items-center gap-2 rounded px-1.5 ${i === index ? 'bg-primary/15' : 'hover:bg-surface2'}`}>
            <span title={what} className={`w-3 shrink-0 text-center font-mono text-[10px] ${tone}`}>{mark}</span>
            <span className="min-w-0 shrink-0 max-w-[60%] truncate font-mono">{o.label}</span>
            <span className="min-w-0 flex-1 truncate text-right text-[11px] text-muted">{[o.info, o.detail].filter(Boolean).join(' · ')}</span>
          </li>
        )
      })}
    </ul>, document.body)
}

export function NameCard({ card, at, onOpen, onEnter, onLeave }) {
  return createPortal(
    <div role="tooltip" onMouseEnter={onEnter} onMouseLeave={onLeave} style={place(at, 380, 220)}
      className="fixed z-50 max-h-[260px] w-[380px] max-w-[calc(100vw-16px)] overflow-auto rounded-lg border bg-surface p-2.5 text-xs shadow-xl">
      <NameCardBody card={card} onOpen={onOpen} />
    </div>, document.body)
}

const SHOWN = 12
export function NameCardBody({ card, onOpen }) {
  const cols = card.columns || []
  const size = [card.rows != null && card.kind !== 'view' ? `about ${fmtNumber(card.rows)} ${card.unit || 'rows'}` : '', card.bytes ? fmtBytes(card.bytes) : ''].filter(Boolean).join(', ')
  return (
    <>
      <div className="flex items-center gap-2">
        <span className="min-w-0 truncate font-mono font-semibold">{card.title}</span>
        <span className="text-[11px] text-muted">{card.kind}{size ? `, ${size}` : ''}</span>
        <span className="flex-1" />
        {card.open && onOpen && (
          <button onClick={() => onOpen(card.open)} className="flex shrink-0 items-center gap-1 rounded border px-1.5 py-0.5 text-[11px] hover:bg-surface2">
            <Icon.Table size={11} /> Open
          </button>
        )}
      </div>
      {card.code && <pre className="mt-1.5 whitespace-pre-wrap break-words font-mono text-[11px]">{card.code}</pre>}
      {card.text && <p className="mt-1.5 text-muted">{card.text}</p>}
      {(card.lines || []).length > 0 && (
        <dl className="mt-1.5 grid grid-cols-[auto_1fr] gap-x-3 gap-y-0.5">
          {card.lines.map(([k, v]) => [<dt key={k} className="text-muted">{k}</dt>, <dd key={`${k}v`} className="break-words font-mono text-[11px]">{v}</dd>])}
        </dl>
      )}
      {cols.length > 0 && (
        <table className="mt-1.5 w-full font-mono text-[11px]">
          <tbody>
            {cols.slice(0, SHOWN).map((c) => (
              <tr key={c.name}><td className="pr-3">{c.name}</td><td className="pr-3 text-muted">{c.detail}</td><td className="text-right text-muted">{c.key}</td></tr>
            ))}
          </tbody>
        </table>
      )}
      {cols.length > SHOWN && <p className="mt-1 text-[11px] text-muted">and {cols.length - SHOWN} more {card.unit ? 'fields' : 'columns'}</p>}
    </>
  )
}
