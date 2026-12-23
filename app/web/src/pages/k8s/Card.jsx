import { memo } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { fmtTime, fmtDateTime } from '../../lib/time.js'
import { isHighlighted, changeNote, isFresh, TONE_LABEL } from '../../lib/k8sStates.js'
import { agoText, plural, toneKey } from '../../lib/k8sBoard.js'
import { UsageBars } from './Bars.jsx'
import RoleLine from './RoleLine.jsx'

// Card.jsx: an object as the board draws it. A card's colour is the object's own tone and nothing
// else (docs/KUBERNETES_STATES.md, Colours); what DBCanvas works out stands on it as chips.

export const CARD_W = 248
export const CARD_W_COMPACT = 188

// Backgrounds are tinted rather than solid so that both themes stay readable, and so a red card
// is still a card rather than a block of colour.
export const TONE_CARD = {
  bad: 'border-danger/60 bg-danger/10',
  warn: 'border-warning/60 bg-warning/10',
  ok: 'border-border bg-surface',
  done: 'border-border bg-surface2/70',
  gone: 'border-dashed border-muted/60 bg-muted/10',
}
export const TONE_ROW = {
  bad: 'bg-danger/20 text-danger',
  warn: 'bg-warning/20 text-warning',
  ok: '',
  done: 'text-muted',
  gone: 'text-muted line-through',
  '': '',
}
export const TONE_BADGE = { bad: 'danger', warn: 'warning', ok: 'success', done: 'muted', gone: 'muted' }
export const TONE_DOT = { bad: 'bg-danger', warn: 'bg-warning', ok: 'bg-success', done: 'bg-muted', gone: 'border border-dashed border-muted bg-transparent' }
export const TONE_TEXT = { bad: 'text-danger', warn: 'text-warning', ok: 'text-success', done: 'text-muted', gone: 'text-muted' }

export const toneOf = toneKey

export function ToneDot({ tone, className = '' }) {
  return <span role="img" aria-label={TONE_LABEL[tone]} title={TONE_LABEL[tone]} className={`inline-block h-2 w-2 shrink-0 rounded-full ${TONE_DOT[tone] || TONE_DOT.done} ${className}`} />
}

// CardName keeps the end of a long name in sight and cuts before it, whatever the card's width.
export function CardName({ name, className = '' }) {
  const cut = name.length > 14 ? name.length - 6 : name.length
  return <span title={name} className={`flex min-w-0 ${className}`}><span className="truncate">{name.slice(0, cut)}</span>{cut < name.length && <span className="shrink-0">{name.slice(cut)}</span>}</span>
}

// visibleProps picks what fits on a card: red rows first, then amber, then the rest, capped.
// The row that caused the colour has to be one of the ones that fit.
export function visibleProps(obj, cap = 4) {
  const props = obj.props || []
  const of = (t) => props.filter((p) => p.tone === t)
  const plain = props.filter((p) => p.tone !== 'bad' && p.tone !== 'warn')
  return [...of('bad'), ...of('warn'), ...plain].slice(0, cap)
}

// Times come as the cluster writes them, in UTC: a card says how long ago, a pane both.
const STAMP = /^\d{4}-\d\d-\d\dT\d\d:\d\d(:\d\d(\.\d+)?)?Z$/
export function valueText(v, now, wide) {
  if (!STAMP.test(v || '')) return v
  const d = now - Date.parse(v)
  const ago = d >= 0 ? `${agoText(d)} ago` : `in ${agoText(-d)}`
  return wide ? `${fmtDateTime(v)}, ${ago}` : ago
}

export const warningsOf = (o) => o.eventsN || o.events?.length || 0

// PropRow is one property, on a card or in a pane. A value that changed a moment ago gets a ring
// and says where it came from.
export function PropRow({ obj, prop, now, wide = false }) {
  const lit = isHighlighted(obj, prop.key, now)
  const note = changeNote(obj, prop.key, now)
  return (
    <div className={`flex items-baseline justify-between gap-2 rounded px-1 py-0.5 ${TONE_ROW[prop.tone] || ''} ${lit ? 'ring-1 ring-primary' : ''}`}>
      <span className={`shrink-0 text-muted ${wide ? 'text-xs' : 'max-w-[60%] truncate text-[11px]'}`} title={wide ? undefined : prop.key}>{prop.key}</span>
      <span className={`text-right font-mono ${wide ? 'break-all text-xs' : 'truncate text-[11px]'}`} title={wide ? undefined : valueText(prop.value, now, true)}>
        {valueText(prop.value, now, wide)}
        {note && <span className="ml-1 text-primary">{`(${note})`}</span>}
      </span>
    </div>
  )
}

const NOTE_CLASS = {
  because: 'border-warning/50 text-warning', affects: 'border-border text-fg', stuck: 'border-warning/50 text-warning',
  risk: 'border-border text-muted', reason: 'border-border text-fg',
}

// NoteChips are what DBCanvas worked out about an object, beside its tone. "because of" opens the
// object it names; "affects" opens the list of what waits on this one.
export function NoteChips({ obj, notes, onOpen, className = '' }) {
  if (!notes?.length) return null
  return (
    <div className={`flex flex-wrap gap-1 ${className}`}>
      {notes.map((n) => {
        const to = n.to || (n.kind === 'affects' ? obj.key : '')
        const cls = `inline-flex max-w-full items-center gap-1 rounded-full border bg-surface px-1.5 text-[11px] leading-[18px] ${NOTE_CLASS[n.kind] || NOTE_CLASS.reason}`
        const title = n.detail || undefined
        const body = <><span className="truncate">{n.text}</span>{n.kind === 'because' && <span aria-hidden="true">→</span>}</>
        return to && onOpen
          ? <button key={n.kind + n.text} type="button" title={title} onClick={(e) => { e.stopPropagation(); onOpen(to, n.kind === 'affects' ? 'related' : undefined) }} className={`${cls} hover:bg-surface2`}>{body}</button>
          : <span key={n.kind + n.text} title={title} className={cls}>{body}</span>
      })}
    </div>
  )
}

// Watchers is who else has this object open.
export function Watchers({ who }) {
  if (!who?.length) return null
  return (
    <span className="flex -space-x-1" title={`${who.map((v) => v.user).join(', ')} ${who.length === 1 ? 'has' : 'have'} this open`}>
      {who.slice(0, 3).map((v) => (
        <span key={v.id} className="flex h-4 w-4 items-center justify-center rounded-full border border-surface bg-accent text-[9px] font-semibold text-white">{(v.user || '?').slice(0, 1).toUpperCase()}</span>
      ))}
    </span>
  )
}

// cardState is the classes a card wears for being selected, lit by a neighbour, or put aside.
export function cardState({ selected, fresh, lit, dim }) {
  return `${selected ? 'ring-2 ring-primary' : fresh ? 'ring-2 ring-accent motion-safe:animate-[k8s-arrive_1.2s_ease-out]' : lit ? 'ring-1 ring-primary/70' : ''} ${dim ? 'opacity-45' : ''}`
}

// cardKeys are what every card carries: the page finds, focuses and measures cards by them.
export const cardProps = (obj, { onOpen, onHover, onMenu }) => ({
  role: 'button', tabIndex: 0, 'data-k8s-card': obj.key, 'data-tone': toneOf(obj),
  onClick: (e) => { if (!e.target.closest('button')) onOpen(obj.key) },
  onPointerEnter: (e) => { if (e.pointerType !== 'touch') onHover?.(obj.key) }, onPointerLeave: () => onHover?.(''),
  onContextMenu: onMenu ? (e) => { e.preventDefault(); onMenu(obj.key, e.clientX, e.clientY) } : undefined,
})

export const Dots = ({ size = 13 }) => <svg width={size} height={size} viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><circle cx="5" cy="12" r="2" /><circle cx="12" cy="12" r="2" /><circle cx="19" cy="12" r="2" /></svg>

export function MenuButton({ obj, onMenu, size = 13 }) {
  if (!onMenu) return null
  return (
    <button type="button" aria-label={`More for ${obj.name}`} aria-haspopup="menu" title="More"
      onClick={(e) => { e.stopPropagation(); const r = e.currentTarget.getBoundingClientRect(); onMenu(obj.key, r.left, r.bottom + 4) }}
      className="rounded p-0.5 text-muted opacity-60 hover:bg-surface2 hover:text-fg hover:opacity-100 focus-visible:opacity-100 group-hover:opacity-100">
      <Dots size={size} />
    </button>
  )
}

// StateCard is one object in a column of the Kinds view, with its properties.
export const StateCard = memo(function StateCard({ obj, now, selected, pinned, lit, dim, roomy, density = 'comfortable', notes, role, usage, annotated, watchers,
  onOpen, onPin, onDismiss, onHover, onMenu, onNote }) {
  const tone = toneOf(obj)
  const compact = density === 'compact'
  const props = visibleProps(obj, roomy ? 99 : compact ? 2 : 4)
  const rest = (obj.props?.length ?? 0) - props.length
  const n = warningsOf(obj)
  if (density === 'rows') return <RowCard {...{ obj, now, selected, lit, dim, notes, role, watchers, onOpen, onHover, onMenu, onNote, onDismiss }} />
  return (
    <div {...cardProps(obj, { onOpen, onHover, onMenu })} aria-label={`${obj.kind} ${obj.name}: ${obj.gone ? 'deleted' : obj.summary}`}
      style={{ width: compact ? CARD_W_COMPACT : CARD_W }}
      className={`group cursor-pointer rounded-lg border text-left transition-shadow focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary ${compact ? 'p-1.5' : 'p-2'}
        ${TONE_CARD[tone] || TONE_CARD.ok} ${cardState({ selected, fresh: isFresh(obj, now), lit, dim })}`}>
      <div className="flex items-start justify-between gap-1">
        <div className="min-w-0">
          <CardName name={obj.name} className={`font-mono text-xs font-semibold ${obj.gone ? 'text-muted line-through' : 'text-fg'}`} />
          {!compact && <div className="truncate text-[11px] text-muted">{obj.namespace || 'cluster'}</div>}
        </div>
        <div className="flex shrink-0 items-center gap-0.5">
          <Watchers who={watchers} />
          {annotated && <span title="Somebody left a note" className="text-primary"><Icon.Chat size={12} /></span>}
          {n > 0 && <span title={plural(n, 'warning event')} className="rounded bg-warning/20 px-1 text-[11px] font-medium text-warning">{`!${n}`}</span>}
          {onPin && (
            <button type="button" title={pinned ? 'Unpin this object' : 'Pin this object'} onClick={(e) => { e.stopPropagation(); onPin(obj.key) }}
              className={`rounded p-0.5 hover:bg-surface2 ${pinned ? 'text-primary' : 'text-muted'}`}>
              <Icon.Pin size={12} />
            </button>
          )}
          {obj.gone && onDismiss && <DismissButton obj={obj} onDismiss={onDismiss} />}
          <MenuButton obj={obj} onMenu={onMenu} />
        </div>
      </div>
      <div className={`truncate text-[11px] font-medium ${compact ? '' : 'mt-1'}`}><Says obj={obj} /></div>
      {!obj.gone && role && <RoleLine role={role} />}
      {!obj.gone && usage && <UsageBars usage={usage} compact />}
      <NoteChips obj={obj} notes={notes} onOpen={onNote} className="mt-1" />
      <div className="mt-1 space-y-0.5">
        {props.map((p) => <PropRow key={p.key} obj={obj} prop={p} now={now} />)}
        {rest > 0 && <div className="px-1 text-[11px] text-muted" title={(obj.props || []).filter((p) => !props.includes(p)).map((p) => `${p.key}: ${p.value}`).join('\n')}>{`+${rest} more`}</div>}
      </div>
    </div>
  )
})

// Says is what an object says of itself; one that is gone says when it went.
export function Says({ obj }) {
  return obj.gone ? <span title={fmtDateTime(obj.gone)}>{`deleted ${fmtTime(obj.gone)}`}</span> : obj.summary
}

export function DismissButton({ obj, onDismiss }) {
  return (
    <button type="button" title="Dismiss this deleted object" aria-label={`Dismiss ${obj.name}`} onClick={(e) => { e.stopPropagation(); onDismiss(obj.key) }}
      className="rounded p-0.5 text-muted hover:bg-surface2 hover:text-fg">
      <Icon.Close size={12} />
    </button>
  )
}

// RowCard is one object as one line.
export function RowCard({ obj, now, selected, lit, dim, notes, role, watchers, mark, onOpen, onHover, onMenu, onNote, onDismiss }) {
  const tone = toneOf(obj)
  return (
    <div {...cardProps(obj, { onOpen, onHover, onMenu })} aria-label={`${obj.kind} ${obj.name}: ${obj.gone ? 'deleted' : obj.summary}`}
      className={`group flex min-w-64 cursor-pointer items-center gap-2 rounded border px-2 py-0.5 text-xs focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary ${TONE_CARD[tone] || TONE_CARD.ok} ${cardState({ selected, fresh: isFresh(obj, now), lit, dim })}`}>
      <ToneDot tone={tone} />
      <CardName name={obj.name} className={`max-w-[60%] shrink-0 font-mono ${obj.gone ? 'text-muted line-through' : ''}`} />
      <RevisionMark mark={mark} />
      <span className={`shrink-0 ${TONE_TEXT[tone]}`}><Says obj={obj} /></span>
      {role && !obj.gone && <span className="min-w-0 truncate text-muted">{role.text}</span>}
      <NoteChips obj={obj} notes={notes} onOpen={onNote} />
      <span className="ml-auto flex min-w-0 items-center gap-1 text-[11px] text-muted"><span className="truncate" title={obj.node}>{obj.node}</span><Watchers who={watchers} />
        {obj.gone && onDismiss && <DismissButton obj={obj} onDismiss={onDismiss} />}<MenuButton obj={obj} onMenu={onMenu} /></span>
    </div>
  )
}

const MARKS = { new: ['new revision', 'bg-success/15 text-success'], next: ['next to restart', 'bg-warning/15 text-warning'], old: ['to do', 'bg-muted/15 text-muted'] }
export function RevisionMark({ mark }) {
  if (!MARKS[mark]) return null
  return <span className={`shrink-0 rounded-full px-1.5 text-[11px] leading-4 ${MARKS[mark][1]}`}>{MARKS[mark][0]}</span>
}

// PodCard is a pod in its workload's lane: what it says, its role, its use, where it runs.
export const PodCard = memo(function PodCard({ obj, now, selected, lit, dim, density, notes, role, usage, mark, annotated, watchers, onOpen, onDismiss, onHover, onMenu, onNote }) {
  if (density === 'rows') return <RowCard {...{ obj, now, selected, lit, dim, notes, role, mark, watchers, onOpen, onHover, onMenu, onNote, onDismiss }} />
  const tone = toneOf(obj)
  const compact = density === 'compact'
  // The rows that made it amber or red, and what has just changed: the rest is in the pane.
  const rows = obj.gone ? [] : (obj.props || []).filter((p) => (p.tone === 'bad' || p.tone === 'warn' || isHighlighted(obj, p.key, now)) && p.key !== 'Phase' && p.key !== 'Ready')
  const changed = obj.gone ? '' : changeNote(obj, 'Ready', now) || changeNote(obj, 'Phase', now)
  const n = warningsOf(obj)
  return (
    <div {...cardProps(obj, { onOpen, onHover, onMenu })} aria-label={`Pod ${obj.name}: ${obj.gone ? 'deleted' : obj.summary}`}
      className={`group min-w-0 cursor-pointer rounded-xl border text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary ${compact ? 'px-2 py-1.5' : 'px-2.5 py-2'}
        ${TONE_CARD[tone] || TONE_CARD.ok} ${cardState({ selected, fresh: isFresh(obj, now), lit, dim })}`}>
      <div className="flex items-center gap-1.5">
        <ToneDot tone={tone} />
        <CardName name={obj.name} className={`text-[13px] font-semibold ${obj.gone ? 'text-muted line-through' : 'text-fg'}`} />
        <span className="ml-auto flex shrink-0 items-center gap-0.5">
          <Watchers who={watchers} />
          {annotated && <span title="Somebody left a note" className="text-primary"><Icon.Chat size={12} /></span>}
          {n > 0 && !obj.gone && <span title={plural(n, 'warning event')} className="rounded bg-warning/20 px-1 text-[11px] font-medium text-warning">{`!${n}`}</span>}
          {obj.gone && onDismiss && <DismissButton obj={obj} onDismiss={onDismiss} />}
          <MenuButton obj={obj} onMenu={onMenu} />
        </span>
      </div>
      <div className="flex flex-wrap items-center gap-x-1.5">
        <span className={`text-[13px] font-semibold ${TONE_TEXT[tone]}`}><Says obj={obj} /></span>
        {changed && <span className="text-[11px] text-primary">{changed}</span>}
        <RevisionMark mark={mark} />
      </div>
      {!obj.gone && role && <RoleLine role={role} />}
      {rows.slice(0, compact ? 1 : 3).map((p) => <PropRow key={p.key} obj={obj} prop={p} now={now} />)}
      {!obj.gone && usage && <UsageBars usage={usage} compact />}
      <NoteChips obj={obj} notes={notes} onOpen={onNote} className="mt-1" />
      {!compact && <div className="mt-0.5 truncate text-[11px] text-muted" title={obj.node}>{obj.gone ? (obj.node ? `was on ${obj.node}` : '') : obj.node || 'no node'}</div>}
    </div>
  )
})

// StackCard is several healthy pods that say the same. Pressing it lays them out.
export function StackCard({ item, name, dim, lit, role, usage, density, watchers, onExpand }) {
  const { pods, pod } = item
  const nodes = [...new Set(pods.map((p) => p.node).filter(Boolean))]
  return (
    <button type="button" data-k8s-card={item.key} data-tone="ok" onClick={() => onExpand(item)} title={`${pods.map((p) => p.name).join('\n')}\n\nShow each`}
      className={`min-w-0 rounded-xl border bg-surface text-left shadow-[3px_3px_0_-1px_var(--surface),3px_3px_0_0_var(--border)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary ${density === 'comfortable' ? 'px-2.5 py-2' : 'px-2 py-1.5'} ${cardState({ lit, dim })}`}>
      <div className="flex items-center gap-1.5">
        <ToneDot tone="ok" />
        <span className="min-w-0 truncate text-[13px] font-semibold text-fg">{name}</span>
        <span className="shrink-0 text-[13px] font-semibold text-muted">{`×${pods.length}`}</span>
        <span className="ml-auto flex shrink-0 items-center gap-1"><Watchers who={watchers} /><Icon.Chevron size={13} className="text-muted" /></span>
      </div>
      <div className="text-[13px] font-semibold text-success">{pod.summary}</div>
      {role && <RoleLine role={role} />}
      {usage && <UsageBars usage={usage} compact />}
      {density === 'comfortable' && nodes.length > 0 && <div className="mt-0.5 truncate text-[11px] text-muted">{nodes.length === 1 ? nodes[0] : plural(nodes.length, 'node')}</div>}
    </button>
  )
}

// ObjectLine is an object as a line of text with its dot, where a card would be too much.
export function ObjectLine({ obj, text, dim, lit, selected, onOpen, onHover, onMenu, className = '' }) {
  return (
    <div {...cardProps(obj, { onOpen, onHover, onMenu })} aria-label={`${obj.kind} ${obj.name}: ${obj.gone ? 'deleted' : obj.summary}`} title={text.includes(obj.name) ? text : `${obj.name}: ${text}`}
      className={`flex min-w-0 cursor-pointer items-center gap-1.5 rounded px-1 text-xs hover:bg-surface2 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary ${selected ? 'bg-primary/15' : ''} ${lit ? 'ring-1 ring-primary/70' : ''} ${dim ? 'opacity-45' : ''} ${className}`}>
      <ToneDot tone={toneOf(obj)} />
      <span className={`min-w-0 truncate ${obj.gone ? 'text-muted line-through' : ''}`}>{text}</span>
    </div>
  )
}
