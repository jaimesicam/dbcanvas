import { useState } from 'react'
import { useDialog } from '../../components/Dialog.jsx'
import { Icon } from '../../components/Icons.jsx'
import { Button } from '../../components/ui.jsx'
import { clusterText, commandsOf, plural, shownProblems, sinceText } from '../../lib/opsShell.js'
import { Menu } from '../k8s/Menu.jsx'
import { CaseRows } from '../opdebug/OutMenu.jsx'
import Evidence from './Evidence.jsx'
import { Finding } from './Folds.jsx'
import { Ask } from './MissingCard.jsx'
import { At, Cmd, Failed, Fold, Panel, Row, Severity, Trust, TrustLegend, linkCls } from './bits.jsx'
import { StillTrue } from './parts.jsx'

const ROLE = { cause: 'Cause', consequence: 'Then', risk: 'And next' }
const WASH = { cause: 'bg-danger/5', risk: 'bg-warning/5' }

// Steps: cause and consequences, each a button that shows what it rests on.
export function Steps({ ctx, p, step }) {
  const key = (e) => {
    const by = { ArrowRight: 1, ArrowLeft: -1 }[e.key]
    if (!by) return
    e.preventDefault()
    const n = Math.max(0, Math.min(p.steps.length - 1, step + by))
    ctx.setStep(n)
    e.currentTarget.children[n]?.querySelector('button')?.focus()
  }
  return (
    <ol onKeyDown={key} aria-label="Cause and consequences" className="mt-2.5 grid grid-cols-[repeat(auto-fit,minmax(170px,1fr))] gap-2.5">
      {p.steps.map((s, i) => {
        const files = new Set((s.evidence || []).map((e) => e.file).filter(Boolean)).size
        return (
          <li key={i}>
            <button type="button" aria-pressed={i === step} onClick={() => ctx.setStep(i)} className={`flex h-full w-full flex-col rounded-xl border-2 px-3 py-2.5 text-left ${i === step ? 'border-primary' : 'border-border hover:border-primary/40'} ${WASH[s.role] || ''}`}>
              <span className="text-[11px] text-muted">{ROLE[s.role] || 'Then'}{s.at > 0 && <> · <At ctx={ctx} ms={s.at} /></>}</span>
              <span className="mt-0.5 text-[13px] font-semibold leading-snug [overflow-wrap:anywhere]">{ctx.fmt.inZone(s.title)}</span>
              {s.detail && <span className="mt-0.5 text-xs text-muted [overflow-wrap:anywhere]">{ctx.fmt.inZone(s.detail)}</span>}
              <span className="mt-auto pt-2"><Trust trust={s.trust} rule={s.rule} files={files} /></span>
            </button>
          </li>
        )
      })}
    </ol>
  )
}

export function WhatToDo({ ctx, p }) {
  if (!p.next?.length) return null
  const cmds = commandsOf(p)
  const docs = [...new Set(p.next.map((n) => n.doc).filter(Boolean))]
  return (
    <Panel title="What to do" pad={false}>
      <ol className="space-y-2.5 px-4 py-3 text-[13px]">
        {p.next.map((n, i) => (
          <li key={i}><b className="font-semibold">{i + 1}. {ctx.fmt.inZone(n.title)}</b>{n.text && <span className="text-muted"> {ctx.fmt.inZone(n.text)}</span>}<Cmd ctx={ctx} text={n.cmd} />
            {n.doc && docs.length > 1 && <a className={`${linkCls} text-xs`} href={n.doc} target="_blank" rel="noreferrer">Documentation of this step</a>}</li>
        ))}
      </ol>
      {(cmds || docs.length === 1) && (
        <div className="flex flex-wrap gap-2 border-t px-4 py-2.5">
          {cmds && <Button size="sm" variant="outline" onClick={() => ctx.copy(cmds, 'The commands are copied. Read them before you run them: DBCanvas ran none.')}><Icon.Copy size={13} /> Copy the commands</Button>}
          {docs.length === 1 && <a href={docs[0]} target="_blank" rel="noreferrer" className="ui-btn inline-flex items-center gap-1 rounded-lg border px-2.5 py-1.5 text-xs font-medium hover:bg-surface2">Operator documentation <Icon.External size={12} /></a>}
        </div>
      )}
    </Panel>
  )
}

export function Settle({ ctx, p }) {
  if (!p.alternatives?.length && !p.ask?.length) return null
  return (
    <Panel title="What would settle it" sub="Other readings that fit the same facts, and what would rule each out." pad={false}>
      {(p.alternatives || []).map((a, i) => <Row key={`a${i}`}><b className="font-semibold">{a.what}</b> <span className="text-muted">{ctx.fmt.inZone(a.why)}</span><Cmd ctx={ctx} text={a.cmd} /></Row>)}
      {(p.ask || []).map((a, i) => <Row key={`q${i}`}><Ask ctx={ctx} ask={a} /></Row>)}
    </Panel>
  )
}

export function KnownAndSeen({ ctx, p }) {
  return (
    <>
      {p.known?.length > 0 && (
        <Panel title="Known issue" sub="A match on a signature, not a diagnosis." pad={false}>
          {p.known.map((k) => (
            <Row key={k.key}>{k.url ? <a className={linkCls} href={k.url} target="_blank" rel="noreferrer">{k.key}</a> : <b className="font-semibold">{k.key}</b>} {k.title}
              <div className="text-xs text-muted">{k.fixed ? `Fixed in ${k.fixed}. ` : 'No release with a fix is recorded. '}{k.checked && `Entry checked ${k.checked}.`}</div></Row>
          ))}
        </Panel>
      )}
      {p.seenIn?.length > 0 && (
        <Panel>
          <p className="text-[13px] text-muted"><b className="font-semibold text-fg">Seen before.</b> The same problem is in {plural(p.seenIn.length, 'other kept capture')}:</p>
          <ul className="mt-1.5 space-y-1 text-[13px]">
            {p.seenIn.map((s) => <li key={s.dump} className="flex flex-wrap gap-x-2"><span className="min-w-0">{s.name}</span>{s.at && <span className="text-muted">{ctx.fmt.short(s.at)}</span>}<button type="button" className={linkCls} onClick={() => ctx.openCompare(s.dump)}>Compare with it</button></li>)}
          </ul>
        </Panel>
      )}
    </>
  )
}

function TryIt({ ctx, p }) {
  return (
    <Panel title="Try it here">
      <p className="text-[13px] text-muted">Deploy a cluster with the same operator, versions and custom resource{p.makeIt ? ', then make this problem happen on it' : ''}. Secrets are generated, not copied. It is not the same cluster: storage, node sizes and data differ. The stack file is shown before anything is deployed.</p>
      <Button size="sm" className="mt-2.5" onClick={() => ctx.openCopy(p)}>Deploy a copy…</Button>
    </Panel>
  )
}

export default function ProblemView({ ctx, id }) {
  const { report } = ctx
  const [dialog, ask] = useDialog()
  const [caseAt, setCaseAt] = useState(null)
  const p = report.problems.find((x) => x.id === id)
  const crumbs = (more) => (
    <nav aria-label="Where this is" className="text-xs text-muted"><button type="button" className={linkCls} onClick={() => ctx.openProblem('')}>Operator Summary</button>{report.clusters.length > 0 && ` / ${report.cluster === 'all' ? 'all clusters' : clusterText(report).split(' · ')[0]}`} / {more}</nav>
  )
  if (!p) {
    return (
      <div className="space-y-3">
        {crumbs('a problem')}
        <Failed error={ctx.cluster !== 'all' && report.clusters.length > 1 ? 'This problem is not one of the picked cluster.' : 'This problem is not in the capture as it is read now.'} />
        <div className="flex gap-2">
          {ctx.cluster !== 'all' && report.clusters.length > 1 && <Button variant="outline" onClick={() => { ctx.setCluster('all'); ctx.openProblem(id) }}>Look in every cluster</Button>}
          <Button variant="outline" onClick={() => ctx.openProblem('')}>All problems</Button>
        </div>
      </div>
    )
  }
  const shown = shownProblems(report, ctx.matches)
  const list = shown.some((x) => x.id === id) ? shown : report.problems
  const i = list.indexOf(p)
  const next = list.length > 1 ? list[(i + 1) % list.length] : null
  const step = Math.min(ctx.step || 0, Math.max(0, p.steps.length - 1))
  const mark = async (on, reason = '') => {
    try {
      await ctx.api.mark(p.sig, on, reason)
      ctx.reload()
      if (on) ctx.notify('Marked as expected. It is folded on the Overview, and the account says so.', 'ok', { label: 'Undo', run: () => mark(false) })
      else ctx.notify('It is back among the problems.', 'ok')
    } catch (e) { ctx.notify(`Not changed: ${e.message}`, 'danger') }
  }
  const expect = async () => {
    const reason = await ask.prompt({ title: 'Mark as expected', body: 'The problem folds, and the account says that it was set aside, by whom and why. Kept with this capture.', label: 'Reason', placeholder: 'Lab cluster, backups are not configured', confirmLabel: 'Mark as expected' })
    if (reason) mark(true, reason)
  }
  const findings = (p.explains || []).map((f) => report.findings.find((x) => x.id === f)).filter(Boolean)
  return (
    <div className="space-y-3.5">
      <header className="flex flex-wrap items-center gap-2">
        <div className="min-w-0 flex-[1_1_420px]">
          {crumbs(`problem ${i + 1} of ${list.length}`)}
          <h1 className="text-xl font-semibold leading-tight [overflow-wrap:anywhere]">{ctx.fmt.inZone(p.title)}</h1>
          <p className="mt-0.5 flex flex-wrap items-center gap-x-2.5 text-xs text-muted"><Severity severity={p.severity} /><span>{sinceText(p, report.capturedAt, ctx.fmt)}</span>{p.since > 0 && <button type="button" className={linkCls} onClick={() => ctx.openTime(p.since)}>Show on the timeline</button>}</p>
        </div>
        {p.aside ? <Button variant="outline" onClick={() => mark(false)}>No longer expected</Button> : <Button variant="outline" onClick={expect}>Mark as expected</Button>}
        <Button variant="outline" aria-haspopup="menu" aria-expanded={!!caseAt} onClick={(e) => { const r = e.currentTarget.getBoundingClientRect(); setCaseAt({ x: r.left, y: r.bottom + 4 }) }}>Add to an investigation</Button>
        <Button variant="outline" onClick={() => ctx.copyNote(p)}>Copy as a case note</Button>
        {next && <Button variant="outline" onClick={() => ctx.openProblem(next.id)} title={next.title}>Next problem →</Button>}
      </header>
      {caseAt && <Menu x={caseAt.x} y={caseAt.y} label="Add to an investigation" onClose={() => setCaseAt(null)}><CaseRows ctx={ctx} body={{ problem: p.id }} onDone={() => setCaseAt(null)} /></Menu>}
      {dialog}
      {p.aside && <p role="note" className="rounded-xl border bg-surface2/50 px-4 py-2.5 text-[13px]"><b className="font-semibold">Set aside{p.aside.by ? ` by ${p.aside.by}` : ''}:</b> {p.aside.reason} {p.aside.at && <span className="text-muted">({ctx.fmt.short(p.aside.at)})</span>}</p>}

      <Panel className="shadow-sm">
        {p.detail && <p className="mb-2 max-w-[1120px] text-[15px] leading-6">{ctx.fmt.inZone(p.detail)}{p.rank && <span className="text-muted"> Why it is where it is in the list: {ctx.fmt.inZone(p.rank).replace(/\.$/, '')}.</span>}</p>}
        {p.steps.length > 0 && <><p className="text-xs text-muted">Cause and consequences. Click a step to see what it rests on.</p><Steps ctx={ctx} p={p} step={step} /></>}
        <div className="mt-2.5"><TrustLegend /></div>
      </Panel>

      <div className="grid items-start gap-3.5 min-[1080px]:grid-cols-[minmax(0,1.5fr)_minmax(0,1fr)]">
        <div className="min-w-0 space-y-3.5">
          <Evidence ctx={ctx} p={p} step={step} />
          {findings.length > 0 && <Panel><Fold title={`Explains ${plural(findings.length, 'finding')}`} note="what each object says, that this problem accounts for"><ul className="space-y-2.5">{findings.map((f) => <Finding key={f.id} ctx={ctx} f={f} />)}</ul></Fold></Panel>}
        </div>
        <div className="min-w-0 space-y-3.5">
          <WhatToDo ctx={ctx} p={p} />
          <Settle ctx={ctx} p={p} />
          <StillTrue ctx={ctx} problem={p} wait={null} />
          <KnownAndSeen ctx={ctx} p={p} />
          <TryIt ctx={ctx} p={p} />
        </div>
      </div>
    </div>
  )
}
