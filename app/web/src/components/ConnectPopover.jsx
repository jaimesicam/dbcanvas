import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Button } from './ui.jsx'

// ConnectPopover is what a line dropped between a service and something that uses it would set
// (lib/connections.js), shown beside the drop before anything changes: the sentence, what
// DBCanvas sets up for it at deploy, the extras the properties panel offers with it, and what
// else it changes. Apply writes the same setting the panel would. Enter applies, Esc cancels,
// and a click elsewhere closes it.
//
// An existing connection offers Disconnect instead. A deployed holder offers neither: its
// settings are changed in its panel, which says what can still be applied to it.
export function ConnectPopover({ conn: c, deployed, x, y, onApply, onDisconnect, onOpen, onClose }) {
  const [choices, setChoices] = useState(() => Object.fromEntries(c.choices.map((ch) => [ch.key, ch.on])))
  const ref = useRef(null)
  const [pos, setPos] = useState({ left: x + 12, top: y + 12 })
  const canApply = !deployed && !c.live
  const apply = () => onApply({ ...c.patch, ...choices })

  // Beside the drop, kept on screen: flipped left or up when it would run off an edge.
  useLayoutEffect(() => {
    const r = ref.current?.getBoundingClientRect()
    if (!r) return
    const pad = 12
    const left = x + 12 + r.width > innerWidth - pad ? Math.max(pad, x - 12 - r.width) : x + 12
    const top = y + 12 + r.height > innerHeight - pad ? Math.max(pad, innerHeight - pad - r.height) : y + 12
    setPos({ left, top })
  }, [x, y])

  useEffect(() => {
    const key = (e) => {
      if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); onClose() }
      // Enter on a focused button is that button's own click.
      else if (e.key === 'Enter' && canApply && !(e.target instanceof HTMLButtonElement)) { e.preventDefault(); apply() }
    }
    const down = (e) => { if (ref.current && !ref.current.contains(e.target)) onClose() }
    addEventListener('keydown', key, true)
    addEventListener('pointerdown', down, true)
    return () => { removeEventListener('keydown', key, true); removeEventListener('pointerdown', down, true) }
  })

  // On the page itself: a transformed ancestor would move a fixed box off the drop point.
  const box = (
    <div ref={ref} role="dialog" aria-label={c.title} data-connect-popover=""
      className="fixed z-50 w-96 max-w-[calc(100vw-24px)] space-y-2.5 rounded-xl border bg-surface p-3.5 text-sm shadow-xl"
      style={pos}>
      <div>
        <div className="text-[10px] font-semibold uppercase tracking-wide text-muted">Setting · {c.title}</div>
        <p className="mt-0.5 font-semibold text-fg">{c.sentence}.</p>
        {c.live && <p className="text-xs text-muted">Already connected.</p>}
      </div>
      <div>
        <div className="text-xs font-medium text-muted">What DBCanvas sets up</div>
        <ul className="mt-1 list-disc space-y-1 pl-4 text-xs leading-relaxed text-fg">
          {c.explain.map((t) => <li key={t}><Coded text={t} /></li>)}
        </ul>
      </div>
      {canApply && c.choices.length > 0 && (
        <div className="space-y-1">
          {c.choices.map((ch) => (
            <label key={ch.key} className="flex items-center gap-2 text-xs">
              <input type="checkbox" checked={!!choices[ch.key]} onChange={(e) => setChoices((v) => ({ ...v, [ch.key]: e.target.checked }))} />
              <span>{ch.label}</span>
            </label>
          ))}
        </div>
      )}
      {!deployed && (c.replaces || c.notes.length > 0) && (
        <ul className="space-y-1 text-xs text-warning">
          {c.replaces && <li>Replaces {c.replaces}.</li>}
          {c.notes.map((t) => <li key={t}>{t}</li>)}
        </ul>
      )}
      {deployed && (
        <p className="text-xs text-muted">
          {c.holder.label} is deployed, so this is changed in its settings, which say what can still be applied to it.
        </p>
      )}
      <div className="flex items-center gap-2 pt-1">
        <Button variant="ghost" size="sm" onClick={onOpen}>Open settings</Button>
        <span className="flex-1" />
        {c.live && !deployed && <Button variant="outline" size="sm" onClick={onDisconnect}>Disconnect</Button>}
        {canApply ? (
          <>
            <Button variant="ghost" size="sm" onClick={onClose}>Cancel</Button>
            <Button size="sm" onClick={apply} autoFocus>Apply</Button>
          </>
        ) : (
          <Button variant="subtle" size="sm" onClick={onClose} autoFocus>Close</Button>
        )}
      </div>
    </div>
  )
  return typeof document === 'undefined' ? box : createPortal(box, document.body)
}

// Coded shows `backticked` words of an explanation as code.
function Coded({ text }) {
  return text.split('`').map((part, i) => (i % 2 ? <code key={i} className="font-mono text-[11px]">{part}</code> : part))
}
