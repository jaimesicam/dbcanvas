import { useMemo } from 'react'
import { relationsOf } from '../../lib/k8sBoard.js'
import { NoteChips, ObjectLine } from './Card.jsx'

// Related: what an object belongs to, up to the root, and everything it touches. A row opens it.
export default function Related({ ctx, obj }) {
  const groups = useMemo(() => relationsOf(ctx.model, obj.key), [ctx.model, obj.key])
  const notes = (ctx.model.notes[obj.key] || []).filter((n) => n.kind === 'because' || n.kind === 'affects')
  return (
    <div className="min-h-0 flex-1 space-y-3 overflow-auto px-3 py-2.5">
      {notes.length > 0 && <div><NoteChips obj={obj} notes={notes} onOpen={ctx.open} />{notes.map((n) => n.detail && <p key={n.kind} className="mt-1 text-xs text-muted">{n.detail}</p>)}</div>}
      {groups.map((g) => (
        <section key={g.title} aria-label={g.title}>
          <h4 className="mb-0.5 text-[11px] font-semibold text-muted">{g.title}{g.objects.length > 1 && g.title !== 'Belongs to' ? ` ${g.objects.length}` : ''}</h4>
          {g.objects.map((o, i) => (
            <ObjectLine key={o.key} obj={o} onOpen={ctx.open} onHover={ctx.setHover} onMenu={ctx.cardHandlers?.onMenu} text={`${o.kind} ${o.name}: ${o.gone ? 'deleted' : o.summary}`}
              className={`py-0.5 ${g.title === 'Belongs to' && i ? 'ml-3' : ''}`} />
          ))}
        </section>
      ))}
      {groups.length === 0 && <p className="text-xs text-muted">Nothing on the board is related to it.</p>}
    </div>
  )
}
