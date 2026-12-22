// Find and replace, over the editor's text.
import { useEffect, useRef } from 'react'
import { Icon } from '../../Icons.jsx'
import { keyIs } from '../../../lib/dbxKeys.js'

export function FindBar({ find, patch, count, current, onStep, onReplace, onReplaceAll, onClose }) {
  const box = useRef(null)
  useEffect(() => { if (box.current) { box.current.focus(); box.current.select() } }, [find.asked])
  const input = 'ui-input w-40 rounded border bg-bg px-1.5 py-0.5 font-mono text-xs outline-none focus:border-primary'
  const btn = 'rounded border px-1.5 py-0.5 text-[11px] enabled:hover:bg-surface2 disabled:opacity-50'
  const key = (e, enter) => {
    const back = keyIs(e, 'searchBack')
    if (back || keyIs(e, 'searchNext')) { e.preventDefault(); enter(back ? -1 : 1) } else if (keyIs(e, 'leave')) { e.preventDefault(); onClose() }
    e.stopPropagation()
  }
  return (
    <div role="search" className="flex shrink-0 flex-wrap items-center gap-1.5 border-b bg-surface2/50 px-2 py-1 text-xs">
      <input ref={box} aria-label="Find" placeholder="Find" value={find.q} onChange={(e) => patch({ q: e.target.value })} onKeyDown={(e) => key(e, onStep)} className={input} />
      <button aria-label="Previous match" title="Previous (Shift+Enter)" className={btn} disabled={!count} onClick={() => onStep(-1)}><Icon.Chevron size={11} className="rotate-180" /></button>
      <button aria-label="Next match" title="Next (Enter)" className={btn} disabled={!count} onClick={() => onStep(1)}><Icon.Chevron size={11} /></button>
      <button aria-pressed={find.matchCase} title="Match upper and lower case" onClick={() => patch({ matchCase: !find.matchCase })} className={`${btn} ${find.matchCase ? 'bg-primary/15 text-primary' : ''}`}>Aa</button>
      <span role="status" className="min-w-[70px] text-[11px] tabular-nums text-muted">{!find.q ? '' : count ? `${current + 1} of ${count}` : 'No match'}</span>
      <input aria-label="Replace with" placeholder="Replace with" value={find.by} onChange={(e) => patch({ by: e.target.value })} onKeyDown={(e) => key(e, onReplace)} className={input} />
      <button className={btn} disabled={!count} onClick={onReplace}>Replace</button>
      <button className={btn} disabled={!count} onClick={onReplaceAll}>Replace all</button>
      <span className="flex-1" />
      <button aria-label="Close find" onClick={onClose} className="text-muted hover:text-fg"><Icon.Close size={12} /></button>
    </div>
  )
}
