import { useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { Button } from '../../components/ui.jsx'
import { REPORTS, comparedWith, problemCard, problemCards } from '../../lib/opsOut.js'
import { sendToScratchboard } from '../../lib/scratch/bus.js'
import { Menu, MenuRule, menuItem } from '../k8s/Menu.jsx'
import { CaseRows } from '../opdebug/OutMenu.jsx'

// TakeAway { ctx, problem }: the header's Report button and its menu: the note for a case, the report as a
// file, an investigation, a card per problem on the Scratchboard. With a problem open it comes first; while
// two captures are compared, the reports are of the comparison. Everything is written by the server, with
// secrets by name only.

const Head = ({ children }) => <div className="px-2.5 pb-0.5 pt-1 text-[11px] text-muted">{children}</div>

function Item({ icon, title, onClick, children }) {
  const I = Icon[icon]
  return <button type="button" role="menuitem" title={title} className={menuItem} onClick={onClick}><I size={14} className="shrink-0" /><span className="min-w-0 truncate">{children}</span></button>
}

// TakeRows are the rows of the menu. vs: the capture this one is compared with.
export function TakeRows({ ctx, problem, vs = '', onDone }) {
  const [ask, setAsk] = useState(null) // what goes into an investigation, while it is asked which
  if (ask) return <CaseRows ctx={ctx} body={{ cluster: ctx.cluster, ...ask }} onDone={onDone} />
  const did = (fn) => () => { onDone?.(); fn() }
  const live = (ctx.report.problems || []).filter((p) => !p.aside)
  const request = async () => {
    try { const r = await ctx.api.ask(); await ctx.copy(r?.text || '', 'The request is copied: the commands, and why each is asked for.') } catch (e) { ctx.notify(`Not copied: ${e.message}`, 'danger') }
  }
  const files = (params) => REPORTS.map(([format, label, help]) => (
    <a key={format} role="menuitem" title={help} className={menuItem} href={ctx.api.url('report', { ...params, format })} download onClick={onDone}><Icon.File size={14} className="shrink-0" /><span className="min-w-0 truncate">{label}</span></a>
  ))
  return (
    <>
      {vs && <><Head>This comparison</Head>{files({ with: vs })}<MenuRule /></>}
      {problem && (
        <>
          <Head>This problem</Head>
          <Item icon="Copy" title="Its chain, what to do and what to ask for, as Markdown." onClick={did(() => ctx.copyNote(problem))}>Copy as a case note</Item>
          <Item icon="Plus" title="As evidence, on the same clock as logs and packets." onClick={() => setAsk({ problem: problem.id })}>Add to an investigation…</Item>
          <Item icon="Check" title="Its next steps as a checklist." onClick={did(() => sendToScratchboard(problemCard(ctx.report, problem)))}>A card on the Scratchboard</Item>
          <MenuRule />
        </>
      )}
      {ctx.time > 0 && ctx.tab === 'timeline' && !problem && (
        <>
          <Head>The moment on the timeline, {ctx.fmt.time(ctx.time)}</Head>
          <Item icon="Plus" title="What was recorded within 30 seconds of it, as evidence." onClick={() => setAsk({ at: ctx.time })}>Add to an investigation…</Item>
          <MenuRule />
        </>
      )}
      <Head>The whole capture</Head>
      <Item icon="Copy" title="The account, the problems, what to do and what to ask for, as Markdown." onClick={did(() => ctx.copyNote())}>Copy as a case note</Item>
      <Item icon="Copy" title="One message with the commands that get what the capture lacks." onClick={did(request)}>Copy the request for what is missing</Item>
      {!vs && files({})}
      <Item icon="Plus" title="As evidence, on the same clock as logs and packets. The capture is then kept for good." onClick={() => setAsk({})}>Add to an investigation…</Item>
      {live.length > 0 && <Item icon="Check" title="One checklist per problem, with its next steps." onClick={did(() => problemCards(ctx.report, live).forEach(sendToScratchboard))}>{live.length === 1 ? 'A card on the Scratchboard' : `${live.length} cards on the Scratchboard, one per problem`}</Item>}
    </>
  )
}

export default function TakeAway({ ctx, problem }) {
  const [at, setAt] = useState(null)
  const open = (e) => { const r = e.currentTarget.getBoundingClientRect(); setAt({ x: r.left, y: r.bottom + 4, vs: comparedWith(location.hash) }) }
  const close = () => setAt(null)
  return (
    <>
      <Button variant="outline" aria-haspopup="menu" aria-expanded={!!at} onClick={open} title="Copy it as a case note, write a report, add it to an investigation"><Icon.File size={14} />Report<Icon.Chevron size={13} /></Button>
      {at && <Menu x={at.x} y={at.y} label="Report" onClose={close}><TakeRows ctx={ctx} problem={problem} vs={at.vs} onDone={close} /></Menu>}
    </>
  )
}
