import { Component, useId, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { Button, inputCls } from '../../components/ui.jsx'

// bits.jsx: the small parts every tab of Operator Summary shares.
//
//   Tone { tone, children, title }      a dot AND a word. tone: good | warn | bad | change | none | done
//   Severity { severity }               critical | warning | note, as a dot and the word
//   Trust { trust, rule }               recorded | inferred | missing, in words
//   Cite { ctx, cite, links }           a claim with its source and its excerpt, the read text marked
//   CiteLink { ctx, cite }              only the source: "pxc/pods.yaml:2340", opens the file there
//   Excerpt { lines }                   the lines of a cite
//   ObjLink { ctx, obj, children, kind }  opens the object's drawer
//   Fold { title, note, open, children }  a line that opens
//   Panel { title, sub, action, id, children, pad }  a card with a heading; pad={false} for rows
//   Row { children }                    a row of a Panel with pad={false}
//   Cmd { ctx, text, label }            a command, with its copy button
//   At { ctx, ms, format }              a time in the page's zone, the other zone on hover
//   Loaded { tab, what, children }      a useTab answer: waiting, the error with Try again, or children(data)
//   Nothing { children }                an empty list in words
//   Pick { label, value, options, onChange }  a small select. options: [value, label] pairs

export const muted = 'text-muted'
export const small = 'text-xs'
export const mono = 'font-mono text-[11px]'
export const thCls = 'whitespace-nowrap px-3 py-1.5 text-left text-[11px] font-medium text-muted'
export const tdCls = 'px-3 py-1.5 align-top text-xs'
export const linkCls = 'text-left font-medium text-primary hover:underline'

const DOT = { good: 'bg-success', warn: 'bg-warning', bad: 'bg-danger', change: 'bg-primary', done: 'bg-muted/50', none: 'border border-muted bg-transparent' }
const INK = { good: 'text-fg', warn: 'text-warning', bad: 'text-danger', change: 'text-fg', done: 'text-muted', none: 'text-muted' }
const WORD = { good: 'Good', warn: 'Take note', bad: 'Failing', change: 'Changed', done: 'Finished', none: 'Not in the capture' }

export const Dot = ({ tone = 'none' }) => <span aria-hidden="true" className={`inline-block h-2 w-2 shrink-0 rounded-full ${DOT[tone] || DOT.none}`} />

export function Tone({ tone = 'none', title, className = '', children }) {
  return <span title={title} className={`inline-flex items-center gap-1.5 ${INK[tone] || INK.none} ${className}`}><Dot tone={tone} />{children ?? WORD[tone] ?? tone}</span>
}

export const SEVERITY = { critical: ['bad', 'Critical'], warning: ['warn', 'Warning'], note: ['none', 'Note'] }
export function Severity({ severity }) {
  const [tone, word] = SEVERITY[severity] || SEVERITY.note
  return <Tone tone={tone} className="text-xs font-semibold">{word}</Tone>
}

export const TRUST = {
  recorded: ['Recorded', 'Written in the capture, or joined by ownership or use.', 'text-success'],
  inferred: ['Inferred', 'Follows from recorded facts by a rule.', 'text-warning'],
  missing: ['Not in the capture', 'It would settle the question, and is missing.', 'text-muted'],
}
export function Trust({ trust = 'recorded', rule = '', files = 0 }) {
  const [word, what, ink] = TRUST[trust] || TRUST.missing
  return <span title={rule ? `${what} The rule: ${rule}.` : what} className={`text-[11px] font-semibold ${ink}`}>{word}{files > 1 ? `, ${files} files` : ''}</span>
}

export function TrustLegend() {
  return (
    <p className="text-xs text-muted">
      <b className="font-semibold text-fg">Recorded</b> is written in the capture. <b className="font-semibold text-fg">Inferred</b> follows from recorded facts by a rule. <b className="font-semibold text-fg">Not in the capture</b> would settle it and is missing.
    </p>
  )
}

export function CiteLink({ ctx, cite, className = '' }) {
  if (!cite?.file) return null
  return (
    <button type="button" title="Open the file at this line" onClick={(e) => { e.stopPropagation(); ctx.openFile(cite.file, cite.line || 0) }}
      className={`${mono} text-left text-primary [overflow-wrap:anywhere] hover:underline ${className}`}>{cite.file}{cite.line > 0 ? `:${cite.line}` : ''}</button>
  )
}

function Line({ l }) {
  const i = l.mark ? l.t.indexOf(l.mark) : -1
  return (
    <div className="flex gap-3">
      <span aria-hidden="true" className="w-10 shrink-0 select-none text-right text-muted/70">{l.n || ''}</span>
      <span className={`whitespace-pre ${l.mark ? 'text-fg' : 'text-muted'}`}>{i < 0 ? l.t || ' ' : <>{l.t.slice(0, i)}<mark className="rounded-sm bg-warning/25 px-0.5 text-fg">{l.mark}</mark>{l.t.slice(i + l.mark.length)}</>}</span>
    </div>
  )
}
export function Excerpt({ lines }) {
  if (!lines?.length) return null
  return <div tabIndex={0} role="group" aria-label="Excerpt" className={`${mono} mt-1.5 overflow-x-auto rounded-lg bg-surface2/60 py-2 pr-3 leading-[17px]`}>{lines.map((l, i) => <Line key={i} l={l} />)}</div>
}

export function Cite({ ctx, cite, links = true, children }) {
  if (!cite) return null
  return (
    <div>
      <div className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5 text-[13px]"><span className="font-semibold">{ctx.fmt.inZone(cite.claim)}</span><CiteLink ctx={ctx} cite={cite} /></div>
      <Excerpt lines={cite.excerpt} />
      {links && (
        <div className="mt-1.5 flex flex-wrap gap-x-3 gap-y-1 text-xs">
          {cite.obj && <button type="button" className={linkCls} onClick={() => ctx.openObject(cite.obj)}>Open the object</button>}
          {cite.at > 0 && <button type="button" className={linkCls} onClick={() => ctx.openTime(cite.at)}>Show on the timeline</button>}
          {cite.obj && <button type="button" className={linkCls} onClick={() => ctx.openStates(cite.obj)}>Open in States</button>}
          {children}
        </div>
      )}
    </div>
  )
}

export function ObjLink({ ctx, obj, kind = false, className = '', children }) {
  if (!obj?.name) return null
  return (
    <button type="button" title={`${obj.kind} ${obj.ns ? `${obj.ns}/` : ''}${obj.name}: open it beside the page`} onClick={(e) => { e.stopPropagation(); ctx.openObject(obj) }}
      className={`text-left font-medium text-primary [overflow-wrap:anywhere] hover:underline ${className}`}>{children ?? `${kind ? `${obj.kind} ` : ''}${obj.name}${obj.container ? ` (${obj.container})` : ''}`}</button>
  )
}

export function Panel({ title, sub, action, id, pad = true, className = '', children }) {
  const h = useId()
  return (
    <section id={id} aria-labelledby={title ? h : undefined} className={`ui-card min-w-0 rounded-xl border bg-surface ${className}`}>
      {title && (
        <div className="flex flex-wrap items-start justify-between gap-2 border-b px-4 py-3">
          <div className="min-w-0 flex-[1_1_200px]"><h2 id={h} className="text-sm font-semibold text-fg">{title}</h2>{sub && <p className="text-xs text-muted">{sub}</p>}</div>
          {action}
        </div>
      )}
      <div className={pad ? 'p-4' : ''}>{children}</div>
    </section>
  )
}
export const Row = ({ className = '', children }) => <div className={`border-b px-4 py-2.5 text-[13px] last:border-b-0 ${className}`}>{children}</div>

export function Fold({ title, note, open: start = false, className = '', children }) {
  const [open, setOpen] = useState(start)
  const id = useId()
  return (
    <div className={className}>
      <button type="button" aria-expanded={open} aria-controls={id} onClick={() => setOpen((v) => !v)} className="flex w-full items-start gap-2 text-left text-[13px] hover:text-primary">
        <Icon.Chevron size={13} aria-hidden="true" className={`mt-0.5 shrink-0 text-muted transition-transform ${open ? '' : '-rotate-90'}`} />
        <span className="min-w-0 flex-1"><span className="font-medium">{title}</span>{note && <span className="ml-2 text-muted">{note}</span>}</span>
      </button>
      <div id={id} hidden={!open} className="pl-5 pt-1.5">{open && children}</div>
    </div>
  )
}

export function Cmd({ ctx, text, label = 'the command', className = '' }) {
  if (!text) return null
  return (
    <div className={`group relative mt-1.5 rounded-lg bg-surface2/60 ${className}`}>
      <pre tabIndex={0} className={`${mono} overflow-x-auto whitespace-pre py-2 pl-3 pr-9 leading-[17px]`}>{text}</pre>
      <button type="button" title={`Copy ${label}`} aria-label={`Copy ${label}`} onClick={() => ctx.copy(text, 'The command is copied.')} className="absolute right-1 top-1 rounded bg-surface2 p-1.5 text-muted hover:bg-surface hover:text-fg"><Icon.Copy size={13} /></button>
    </div>
  )
}

export function At({ ctx, ms, format = 'short', className }) {
  if (!ms) return <span className={className}>not recorded</span>
  return <time dateTime={new Date(ms).toISOString()} title={`${ctx.fmt.hover(ms)}, ${ctx.fmt.ago(ms)}`} className={className}>{ctx.fmt[format](ms)}</time>
}

export const Nothing = ({ children }) => <div className="px-4 py-6 text-center text-xs text-muted">{children}</div>

export function Failed({ error, onAgain }) {
  return (
    <div role="alert" className="flex flex-wrap items-center gap-3 rounded-xl border border-danger/30 bg-danger/10 px-4 py-3 text-xs">
      <Icon.StatusCrit size={15} aria-hidden="true" className="shrink-0 text-danger" /><span className="min-w-0 flex-1">{error}</span>
      {onAgain && <Button size="sm" variant="outline" onClick={onAgain}>Try again</Button>}
    </div>
  )
}
export const Waiting = ({ children = 'Reading the capture…' }) => (
  <div role="status" className="flex items-center gap-2 px-4 py-6 text-xs text-muted"><span aria-hidden="true" className="h-3 w-3 animate-spin rounded-full border-2 border-surface2 border-t-primary" />{children}</div>
)
export function Loaded({ tab, what, children }) {
  if (tab.data) return children(tab.data)
  if (tab.error) return <Failed error={tab.error} onAgain={tab.again} />
  return <Waiting>{what ? `Reading ${what}…` : undefined}</Waiting>
}

export function Pick({ label, value, options, onChange }) {
  return (
    <label className="inline-flex max-w-full flex-wrap items-center gap-1.5 text-xs text-muted">{label}
      <select value={value} onChange={(e) => onChange(e.target.value)} className={`${inputCls} w-auto max-w-full py-1 text-xs`}>{options.map(([v, l]) => <option key={v} value={v}>{l}</option>)}</select>
    </label>
  )
}

// Guard keeps one part's failure in its own place: the rest of the page goes on.
export class Guard extends Component {
  state = { error: null }
  static getDerivedStateFromError(error) { return { error } }
  render() {
    const { error } = this.state
    if (!error) return this.props.children
    const old = /dynamically imported module|Loading chunk|module script/i.test(error.message)
    return old
      ? <Failed error="DBCanvas was updated while this page was open. Reload the page to go on." onAgain={() => location.reload()} />
      : <Failed error={`This part of the page could not be drawn: ${error.message}`} onAgain={() => this.setState({ error: null })} />
  }
}

// Soon stands where a part is not merged yet.
export const Soon = ({ name }) => <Panel><Nothing>{name} is not here yet.</Nothing></Panel>

// LinkText: a link inside a sentence. A button is one box, so a long one drops to a line of its own; this wraps as text does.
export function LinkText({ onClick, className = '', children, ...more }) {
  return <span role="link" tabIndex={0} onClick={onClick} onKeyDown={(e) => { if (e.key === 'Enter') onClick(e) }} className={`cursor-pointer ${className}`} {...more}>{children}</span>
}
