import { useCallback, useRef, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'

// Notices: what happened, in the corner, for a while. useNotices() → [list, notify, drop].
// notify(text, tone, act): tone is info | ok | warn | danger; act { label, run } adds a button.
export function useNotices() {
  const [list, setList] = useState([])
  const n = useRef(0)
  const drop = useCallback((id) => setList((l) => l.filter((x) => x.id !== id)), [])
  const notify = useCallback((text, tone = 'info', act = null) => {
    if (!text) return
    const id = ++n.current
    setList((l) => [...l.filter((x) => x.text !== text), { id, text: String(text), tone, act }].slice(-4))
    setTimeout(() => drop(id), tone === 'danger' || tone === 'warn' ? 14000 : 7000)
  }, [drop])
  return [list, notify, drop]
}

const LOOK = {
  danger: ['StatusCrit', 'text-danger', 'Problem'], warn: ['StatusWarn', 'text-warning', 'Take note'], ok: ['StatusOk', 'text-success', 'Done'], info: ['StatusInfo', 'text-primary', 'Note'],
}
const toneOf = (t) => ({ error: 'danger', bad: 'danger', warning: 'warn', success: 'ok' }[t] || (LOOK[t] ? t : 'info'))

export default function Notices({ list, onDrop }) {
  return (
    <div aria-live="polite" className="pointer-events-none fixed bottom-5 right-5 z-[90] flex w-96 max-w-[calc(100vw-2.5rem)] flex-col gap-2">
      {list.map((x) => {
        const [icon, cls, word] = LOOK[toneOf(x.tone)]
        const I = Icon[icon]
        return (
          <div key={x.id} role={toneOf(x.tone) === 'danger' ? 'alert' : 'status'} className="pointer-events-auto flex items-start gap-2 rounded-xl border bg-surface px-3 py-2.5 text-xs text-fg shadow-xl">
            <I size={15} className={`mt-px shrink-0 ${cls}`} aria-hidden="true" /><span className="sr-only">{word}: </span>
            <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">{x.text}
              {x.act && <button type="button" className="ml-2 font-medium text-primary hover:underline" onClick={() => { onDrop(x.id); x.act.run() }}>{x.act.label}</button>}
            </span>
            <button type="button" aria-label="Close this note" className="shrink-0 rounded p-0.5 text-muted hover:bg-surface2 hover:text-fg" onClick={() => onDrop(x.id)}><Icon.Close size={13} /></button>
          </div>
        )
      })}
    </div>
  )
}
