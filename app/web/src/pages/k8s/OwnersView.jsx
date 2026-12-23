import { useMemo, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { TONE_LABEL, isHighlighted } from '../../lib/k8sStates.js'
import { bandCounts, isCustom, kindCountsText, plural, revisionMarks, rootFacts, sideText, stackPods, toneKey, alarmed } from '../../lib/k8sBoard.js'
import { NoteChips, ObjectLine, PodCard, StackCard, Says, TONE_TEXT, ToneDot, cardProps, cardState, MenuButton, Watchers, StateCard } from './Card.jsx'

// OwnersView: a band per top-level owner, a lane per workload under it: the workload, its pods in
// the order they are restarted, and its storage, Services and budget beside them. What belongs to
// nothing on the board is counted at the end, one line per namespace and tone.

const COLS = 'grid grid-cols-[minmax(150px,210px)_minmax(240px,1fr)_minmax(170px,280px)] gap-3 px-4'

export default function OwnersView({ ctx }) {
  const { owners } = ctx
  const [expanded, setExpanded] = useState(() => new Set())
  const rel = (o) => ({ dim: !!ctx.related && !ctx.related.has(o.key), lit: !!ctx.hoverRelated?.has(o.key) && o.key !== ctx.hover })
  const per = (o) => ({ ...rel(o), selected: ctx.sel?.key === o.key, now: ctx.now, notes: ctx.model.notes[o.key], role: ctx.model.roles[o.key], usage: ctx.model.usage[o.key],
    annotated: ctx.annotations.has(o.key), watchers: ctx.watching.get(o.key), density: ctx.density, ...ctx.cardHandlers })
  const expand = (item) => {
    setExpanded((s) => new Set([...s, ...item.pods.map((p) => p.key)]))
    // The stack that had the focus is gone: the first of its pods takes it.
    requestAnimationFrame(() => document.querySelector(`[data-k8s-card="${item.pod.key}"]`)?.focus({ preventScroll: true }))
  }
  const gone = ctx.model.objects.filter((o) => o.gone).length

  return (
    <div className="flex min-w-[720px] flex-col gap-3">
      {owners.bands.length > 0 && (
        <section aria-label="Owners" className="ui-card overflow-hidden rounded-2xl border bg-surface">
          <div className={`${COLS} border-b py-2 text-[11px] text-muted`} aria-hidden="true">
            <span>Owner</span><span>Pods, in the order they are restarted</span><span>Storage, Services and budget</span>
          </div>
          {owners.bands.map((b) => <Band key={b.key} {...{ band: b, ctx, per, rel, expanded, expand }} />)}
          {gone > 0 && (
            <div className="flex items-center gap-2 px-4 py-2 text-xs text-muted">Deleted objects stay, dashed, until dismissed.
              <button type="button" className="text-primary hover:underline" onClick={ctx.dismissAll}>{`Dismiss ${gone} deleted`}</button></div>
          )}
        </section>
      )}
      {owners.loose.length > 0 && (
        <section aria-label="Not under an owner">
          <h3 className="mb-1.5 text-xs font-semibold text-muted">Not under an owner above</h3>
          <div className="flex flex-wrap items-start gap-2">
            {owners.loose.map((o) => <StateCard key={o.key} obj={o} {...per(o)} pinned={ctx.pinned.has(o.key)} />)}
          </div>
        </section>
      )}
      {owners.folds.length > 0 && <Folds folds={owners.folds} ctx={ctx} rel={rel} />}
    </div>
  )
}

function Band({ band: b, ctx, per, rel, expanded, expand }) {
  const tone = b.root ? toneKey(b.root) : 'ok'
  // A workload with no owner is its own lane; saying it twice is one time too many.
  const single = b.root && !isCustom(b.root)
  const facts = b.root && !single ? rootFacts(b.root) : []
  const counts = bandCounts(b)
  return (
    <div className="border-b last:border-b-0">
      {!single && (
        <div className={`${COLS} py-2.5 ${b.root && !b.faint && tone === 'bad' ? 'bg-danger/8' : b.root && !b.faint && tone === 'warn' ? 'bg-warning/8' : 'bg-surface2/40'}`}>
          {b.root ? <Head obj={b.root} {...per(b.root)} big faint={b.faint} changed={isHighlighted(b.root, 'State', ctx.now)} /> : (
            <div className="min-w-0"><div className="text-[11px] text-muted">Pods with no owner</div><div className="truncate text-[13px] font-semibold">{b.title}</div></div>
          )}
          <div className="min-w-0 self-center text-xs text-muted">
            {facts.length > 0 && <div>{facts.map((f, i) => <span key={f.text}>{i > 0 && ' · '}<span className={f.tone ? `font-medium ${TONE_TEXT[f.tone]}` : ''}>{f.text}</span></span>)}</div>}
            {b.inner.length > 0 && <div className="mt-1 flex flex-wrap gap-x-3">{b.inner.map((o) => <ObjectLine key={o.key} obj={o} text={`${o.kind} ${o.name}: ${o.gone ? 'deleted' : o.summary}`} {...rel(o)} {...ctx.lineHandlers} selected={ctx.sel?.key === o.key} />)}</div>}
            {b.root && !b.faint && ctx.density === 'comfortable' && <NoteChips obj={b.root} notes={ctx.model.notes[b.root.key]} onOpen={ctx.cardHandlers.onNote} className="mt-1" />}
          </div>
          <div className="min-w-0 self-center text-xs text-muted">
            {counts && <div>{b.root ? `owns ${counts}` : counts}</div>}
            <Side list={b.side} ctx={ctx} rel={rel} />
          </div>
        </div>
      )}
      {b.lanes.map((l) => <Lane key={l.key} {...{ lane: l, ctx, per, rel, expanded, expand, single }} />)}
      {b.finished && (
        <div className="px-4 pb-2.5"><FoldButton onClick={() => ctx.toggleFold(b.finished.id)}>{`${plural(b.finished.n, 'older finished run')}`}</FoldButton></div>
      )}
    </div>
  )
}

// Head is a band's or a lane's owner, in the first column.
function Head({ obj, now, selected, dim, lit, notes, watchers, annotated, big, faint, sub, onOpen, onHover, onMenu, onNote }) {
  const tone = toneKey(obj)
  const was = obj.props?.map((p) => (isHighlighted(obj, p.key, now) && /^(Ready|State|Phase|Status)$/.test(p.key) ? obj.changed[p.key].from : null)).find(Boolean)
  return (
    <div {...cardProps(obj, { onOpen, onHover, onMenu })} aria-label={`${obj.kind} ${obj.name}: ${obj.gone ? 'deleted' : obj.summary}`}
      className={`group min-w-0 cursor-pointer self-start rounded-lg px-2 py-0.5 hover:bg-surface2/60 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary ${big ? '-ml-2' : `border-l-2 ${tone === 'bad' ? 'border-l-danger' : tone === 'warn' ? 'border-l-warning' : 'border-l-border'} rounded-l-none`} ${cardState({ selected, lit, dim: dim || faint })}`}>
      <div className="flex items-center gap-1">
        <span className="truncate text-[11px] text-muted">{obj.kind}</span>
        <span className="ml-auto flex items-center gap-0.5"><Watchers who={watchers} />{annotated && <Icon.Chat size={12} className="text-primary" />}<MenuButton obj={obj} onMenu={onMenu} /></span>
      </div>
      <div title={obj.name} className={`break-words text-[13px] font-semibold leading-tight ${obj.gone ? 'text-muted line-through' : ''}`}>{obj.name}</div>
      <div className={`text-[13px] font-semibold ${TONE_TEXT[tone]}`}><Says obj={obj} />{was && <span className="ml-1 text-xs font-normal text-muted">{`was ${was}`}</span>}</div>
      {sub}
      {!big && <NoteChips obj={obj} notes={notes} onOpen={onNote} className="mt-1" />}
    </div>
  )
}

function Lane({ lane: l, ctx, per, rel, expanded, expand, single }) {
  const marks = useMemo(() => revisionMarks(l.pods, l.obj?.kind === 'StatefulSet' ? l.obj.revision : ''), [l.pods, l.obj])
  const apart = useMemo(() => new Set([...expanded, ctx.sel?.key].filter(Boolean)), [expanded, ctx.sel?.key])
  const items = ctx.stack ? stackPods(l.pods, { roles: ctx.model.roles, notes: ctx.model.notes, apart, marks }) : l.pods.map((p) => ({ key: p.key, pod: p, pods: [p] }))
  const min = ctx.density === 'compact' ? 150 : 185
  const loneJob = l.jobs?.length ? l.jobs.map((j) => <ObjectLine key={j.key} obj={j} text={`Job ${j.name}: ${j.gone ? 'deleted' : j.summary}`} {...rel(j)} {...ctx.lineHandlers} selected={ctx.sel?.key === j.key} className="-ml-1" />) : null
  return (
    <div className={`${COLS} items-start ${ctx.density === 'comfortable' ? 'py-3' : 'py-1.5'} ${single ? '' : 'pl-7'} border-t first:border-t-0`}>
      {l.obj ? <Head obj={l.obj} {...per(l.obj)} faint={l.faint} sub={loneJob} />
        : <div className="min-w-0 border-l-2 px-2 py-0.5"><div className="text-[11px] text-muted">{l.kind}</div><div className="break-words text-[13px] font-semibold leading-tight">{l.title}</div></div>}
      <div className={ctx.density === 'rows' ? 'flex min-w-0 flex-col gap-1' : 'grid min-w-0 items-start gap-2'} style={ctx.density === 'rows' ? undefined : { gridTemplateColumns: `repeat(auto-fill, minmax(${min}px, 1fr))` }}>
        {items.map((it) => (it.stack ? (
          <StackCard key={it.key} item={it} name={l.obj?.name || l.title} density={ctx.density} onExpand={expand} role={ctx.model.roles[it.pod.key]}
            watchers={it.pods.flatMap((p) => ctx.watching.get(p.key) || [])} usage={worstUse(it.pods, ctx.model.usage)} dim={!!ctx.related && !it.pods.some((p) => ctx.related.has(p.key))} lit={it.pods.some((p) => ctx.hoverRelated?.has(p.key))} />
        ) : <PodCard key={it.key} obj={it.pod} {...per(it.pod)} mark={marks[it.pod.key]} />))}
        {items.length === 0 && <span className="self-center text-xs text-muted">{l.away ? `${plural(l.away, 'pod')} not asked for` : l.obj?.tone === 'done' ? 'No pods left' : 'No pods'}</span>}
      </div>
      <Side list={l.side} ctx={ctx} rel={rel} />
    </div>
  )
}

// worstUse is the use shown on a stack: that of its fullest pod.
function worstUse(pods, usage) {
  const full = (u) => (u?.memLimit ? u.mem / u.memLimit : u?.mem || 0)
  return pods.map((p) => usage[p.key]).filter(Boolean).sort((a, b) => full(b) - full(a))[0]
}

// Side is what stands beside the pods. What is wrong is always shown; of the healthy ones, five.
function Side({ list, ctx, rel }) {
  const [all, setAll] = useState(false)
  if (!list.length) return null
  let quiet = 0
  const shown = all || ctx.byKind ? list : list.filter((o) => alarmed(o) || ++quiet <= 5)
  return (
    <div className="flex min-w-0 flex-col gap-0.5">
      {shown.map((o) => <ObjectLine key={o.key} obj={o} text={sideText(o, ctx.model)} {...rel(o)} {...ctx.lineHandlers} selected={ctx.sel?.key === o.key} />)}
      {shown.length < list.length && <button type="button" onClick={() => setAll(true)} className="self-start px-1 text-xs text-primary hover:underline">{`${list.length - shown.length} more`}</button>}
    </div>
  )
}

export function FoldButton({ open, onClick, tone, children }) {
  return (
    <button type="button" aria-expanded={!!open} onClick={onClick} className="flex max-w-full items-center gap-1.5 rounded-lg px-1.5 py-0.5 text-left text-xs text-muted hover:bg-surface2 hover:text-fg">
      <Icon.Chevron size={12} className={`shrink-0 ${open ? '' : '-rotate-90'}`} />
      {tone && <ToneDot tone={tone} />}
      <span className="min-w-0">{children}</span>
    </button>
  )
}

// Folds are the rest of the cluster, counted: a line per namespace and tone, laid out on request.
function Folds({ folds, ctx, rel }) {
  return (
    <section aria-label="Everything else" className="rounded-2xl border border-dashed px-3 py-2">
      <h3 className="px-1.5 pb-1 text-xs font-semibold text-muted">Everything else</h3>
      {folds.map((f) => {
        const system = f.tone === 'system'
        const open = ctx.openFolds.has(f.id)
        const n = f.objects.length
        return (
          <div key={f.id}>
            <FoldButton open={open} tone={system ? 'ok' : f.tone} onClick={() => ctx.toggleFold(f.id)}>
              <span className="font-medium text-fg">{f.namespace || 'No namespace'}</span>
              {`: ${!system ? `${n} ${TONE_LABEL[f.tone].toLowerCase()}` : open ? `the cluster's own, laid out above${n ? `, and ${n} more` : ''}` : `${plural(n, 'object')} of the cluster's own, nothing wrong`}${n ? ` (${kindCountsText(f.objects)})` : ''}`}
            </FoldButton>
            {open && n > 0 && (
              <div className="mb-2 ml-6 grid gap-x-4 gap-y-0.5" style={{ gridTemplateColumns: 'repeat(auto-fill, minmax(260px, 1fr))' }}>
                {f.objects.slice(0, 400).map((o) => <ObjectLine key={o.key} obj={o} text={`${o.kind} ${o.name}: ${o.gone ? 'deleted' : o.summary}`} {...rel(o)} {...ctx.lineHandlers} selected={ctx.sel?.key === o.key} />)}
                {n > 400 && <button type="button" className="text-left text-xs text-primary hover:underline" onClick={() => ctx.setView('table')}>{`${n - 400} more in the table`}</button>}
              </div>
            )}
          </div>
        )
      })}
    </section>
  )
}

