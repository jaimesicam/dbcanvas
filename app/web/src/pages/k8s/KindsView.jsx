import { useEffect, useMemo, useRef, useState } from 'react'
import { zoomAt } from '../../lib/canvas.js'
import { groupByKind, TONE_LABEL } from '../../lib/k8sStates.js'
import { foldColumn, kindPlural } from '../../lib/k8sBoard.js'
import { StateCard, CARD_W, CARD_W_COMPACT } from './Card.jsx'
import { FoldButton } from './OwnersView.jsx'
import Minimap from './Minimap.jsx'

// KindsView: a column per kind, a card per object, on a surface that is dragged and zoomed. Past a
// dozen cards the healthy ones of a column fold into a line per namespace.

export const HOME = { x: 16, y: 12, z: 1 }

export default function KindsView({ ctx }) {
  const box = useRef(null)
  const content = useRef(null)
  const drag = useRef(null)
  const [pan, setPan] = useState(HOME)
  const keep = useMemo(() => new Set([ctx.sel?.key, ...ctx.pinned].filter(Boolean)), [ctx.sel?.key, ctx.pinned])
  const columns = useMemo(() => groupByKind(ctx.shown).map((c) => ({ ...c, ...foldColumn(c.objects, ctx.openFolds, { keep, kind: c.kind }) })), [ctx.shown, ctx.openFolds, keep])

  // The shell's "Fit" and "100%" buttons, and bringing a card into sight.
  useEffect(() => {
    ctx.surface.current = {
      reset: () => setPan(HOME),
      fit: () => {
        const b = box.current?.getBoundingClientRect()
        const c = content.current
        if (!b || !c?.offsetWidth) return
        setPan({ x: 12, y: 12, z: Math.max(0.3, Math.min(1, (b.width - 24) / c.offsetWidth, (b.height - 24) / c.offsetHeight)) })
      },
      reveal: (el, covered) => {
        const b = box.current.getBoundingClientRect()
        const r = el.getBoundingClientRect()
        const right = b.right - covered - 12
        const dx = r.left < b.left ? b.left + 12 - r.left : r.right > right ? Math.max(b.left + 12 - r.left, right - r.right) : 0
        const dy = r.top < b.top ? b.top + 12 - r.top : r.bottom > b.bottom ? b.bottom - 12 - r.bottom : 0
        if (dx || dy) setPan((v) => ({ ...v, x: v.x + dx, y: v.y + dy }))
      },
    }
    return () => { ctx.surface.current = null }
  }, [ctx.surface])

  useEffect(() => {
    const move = (e) => { const d = drag.current; if (d) setPan((v) => ({ ...v, x: d.x + e.clientX - d.sx, y: d.y + e.clientY - d.sy })) }
    const up = () => { drag.current = null }
    addEventListener('pointermove', move)
    addEventListener('pointerup', up)
    const el = box.current
    const wheel = (e) => {
      e.preventDefault()
      const r = el.getBoundingClientRect()
      setPan((v) => zoomAt(v, e.clientX - r.left, e.clientY - r.top, e.deltaY))
    }
    el.addEventListener('wheel', wheel, { passive: false })
    return () => { removeEventListener('pointermove', move); removeEventListener('pointerup', up); el.removeEventListener('wheel', wheel) }
  }, [])

  const width = ctx.density === 'compact' ? CARD_W_COMPACT : ctx.density === 'rows' ? 420 : CARD_W
  return (
    <div ref={box} data-k8s-board onPointerDown={(e) => { if (!e.target.closest('[role="button"], button') && e.button === 0) drag.current = { sx: e.clientX, sy: e.clientY, x: pan.x, y: pan.y } }}
      className="absolute inset-0 cursor-grab touch-none overflow-hidden active:cursor-grabbing">
      <div ref={content} className="absolute left-0 top-0 origin-top-left" style={{ transform: `translate(${pan.x}px, ${pan.y}px) scale(${pan.z})` }}>
        <div className="flex items-start gap-4 p-1">
          {columns.map((col) => (
            <section key={col.kind} aria-label={kindPlural(col.kind, 2)} className="flex flex-col gap-2" style={{ width }}>
              <div className="flex items-baseline justify-between">
                <h3 className="text-xs font-semibold text-fg">{col.kind}</h3>
                <span className="text-[11px] text-muted">{col.objects.length}</span>
              </div>
              {col.folds.map((f) => (
                <FoldButton key={f.id} open={f.open} tone={f.tone} onClick={() => ctx.toggleFold(f.id)}>
                  <span className="font-medium text-fg">{`${f.objects.length} ${TONE_LABEL[f.tone].toLowerCase()}`}</span>{f.namespace ? ` in ${f.namespace}` : ''}
                </FoldButton>
              ))}
              {col.cards.map((o) => (
                <StateCard key={o.key} obj={o} now={ctx.now} selected={ctx.sel?.key === o.key} pinned={ctx.pinned.has(o.key)} roomy={col.cards.length <= 3} density={ctx.density}
                  dim={!!ctx.related && !ctx.related.has(o.key)} lit={!!ctx.hoverRelated?.has(o.key) && ctx.hover !== o.key}
                  notes={ctx.model.notes[o.key]} role={ctx.model.roles[o.key]} usage={ctx.model.usage[o.key]} annotated={ctx.annotations.has(o.key)} watchers={ctx.watching.get(o.key)} {...ctx.cardHandlers} />
              ))}
            </section>
          ))}
        </div>
      </div>
      {ctx.minimap && <Minimap right={ctx.covered} box={box} content={content} version={[ctx.shown, pan, ctx.density, ctx.openFolds]} onGo={(x, y) => {
        const b = box.current.getBoundingClientRect()
        setPan((v) => ({ ...v, x: b.width / 2 - x * v.z, y: b.height / 2 - y * v.z }))
      }} />}
    </div>
  )
}
