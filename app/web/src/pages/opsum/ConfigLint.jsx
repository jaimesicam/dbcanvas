import { useState } from 'react'
import { plural } from '../../lib/opsShell.js'
import { CiteLink, Excerpt, Fold, Nothing, ObjLink, Panel, Row, Severity, linkCls, mono } from './bits.jsx'

// ConfigLint: the settings that are judged. A result is a note unless a problem uses it as its cause.

export const DocLink = ({ href, children = 'Documentation' }) => (href ? <a href={href} target="_blank" rel="noreferrer" className={linkCls}>{children}</a> : null)

export function LintItem({ ctx, lint, label = '', open: start = false }) {
  const [open, setOpen] = useState(start)
  const c = lint.cite
  return (
    <Row>
      <div className="flex flex-wrap items-baseline gap-x-3 gap-y-0.5">
        <Severity severity={lint.severity} />
        <span className="min-w-0 font-semibold">{lint.title}</span>
        {label && <span className="text-xs text-muted">{label}</span>}
      </div>
      {lint.detail && <p className="mt-1 max-w-[85ch] text-[13px]">{ctx.fmt.inZone(lint.detail)}</p>}
      <dl className="mt-1.5 grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-0.5 text-xs">
        <dt className="text-muted">Now</dt>
        <dd className={`${mono} [overflow-wrap:anywhere]`}>{lint.field}{lint.value ? `: ${lint.value}` : ' is not set'}</dd>
        <dt className="text-muted">Better</dt>
        <dd className="[overflow-wrap:anywhere]">{lint.better}</dd>
      </dl>
      <div className="mt-1.5 flex flex-wrap items-baseline gap-x-3 gap-y-1 text-xs">
        <CiteLink ctx={ctx} cite={c} />
        {c?.excerpt?.length > 0 && <button type="button" aria-expanded={open} className={linkCls} onClick={() => setOpen((v) => !v)}>{open ? 'Hide the lines' : 'Show the lines'}</button>}
        <ObjLink ctx={ctx} obj={lint.obj} kind />
        <DocLink href={lint.doc} />
        {lint.problem && <button type="button" className={linkCls} onClick={() => ctx.openProblem(lint.problem)}>Open the problem it belongs to</button>}
      </div>
      {open && <div className="mt-1 text-xs"><span className="text-muted">{c.claim}.</span><Excerpt lines={c.excerpt} /></div>}
    </Row>
  )
}

// ruleGroups sorts the rules by what became of them, over the clusters on screen.
export function ruleGroups(rules) {
  const by = new Map()
  for (const r of rules) {
    const x = by.get(r.id) || { id: r.id, says: r.says, states: [], why: [] }
    x.states.push(r.state)
    if (r.state === 'unjudged' && r.why && !x.why.includes(r.why)) x.why.push(r.why)
    by.set(r.id, x)
  }
  const out = { fine: [], unjudged: [], none: [] }
  for (const x of by.values()) {
    if (x.states.includes('raised')) continue
    if (x.states.includes('unjudged')) out.unjudged.push(x)
    else if (x.states.includes('fine')) out.fine.push(x)
    else out.none.push(x)
  }
  return out
}

export function LintPanel({ ctx, data }) {
  const shown = data.lints.filter((l) => ctx.matches([l.obj], l.severity))
  const hidden = data.lints.length - shown.length
  const g = ruleGroups(data.rules)
  const clusters = new Set(data.rules.map((r) => r.cluster))
  const sub = data.lints.length ? `${plural(data.lints.length, 'setting')} worth a look. A note is no fault by itself: a lab may want it so.` : ''
  if (!data.rules.length) return <Panel title="Settings judged"><Nothing>No custom resource of a database is in this capture, so no setting can be judged.</Nothing></Panel>
  return (
    <Panel title="Settings judged" sub={sub} pad={false}>
      {shown.map((l, i) => <LintItem key={`${l.cluster}/${l.id}/${l.field}/${i}`} ctx={ctx} lint={l} label={clusters.size > 1 ? l.cluster.split('/').filter((_, j) => j !== 1).join('/') : ''} />)}
      {hidden > 0 && <Row><span className="text-muted">{plural(hidden, 'more setting')} do not pass the filters.</span> <button type="button" className={linkCls} onClick={() => ctx.clearFilters()}>Clear the filters</button></Row>}
      {!data.lints.length && <Row>No setting stands out.</Row>}
      {g.fine.length > 0 && (
        <Row><Fold title={`${plural(g.fine.length, 'rule')} found nothing`}>
          <ul className="list-disc space-y-0.5 pl-4 text-xs">{g.fine.map((r) => <li key={r.id}>{r.says}</li>)}</ul>
        </Fold></Row>
      )}
      {g.unjudged.length > 0 && (
        <Row><Fold title={`${plural(g.unjudged.length, 'rule')} could not be judged on this capture`}>
          <ul className="list-disc space-y-0.5 pl-4 text-xs">{g.unjudged.map((r) => <li key={r.id}>{r.says} <span className="text-muted">{r.why.join(' ')}</span></li>)}</ul>
        </Fold></Row>
      )}
      {g.none.length > 0 && (
        <Row><Fold title={`${plural(g.none.length, 'rule')} ${g.none.length === 1 ? 'has' : 'have'} no setting in this operator`}>
          <ul className="list-disc space-y-0.5 pl-4 text-xs">{g.none.map((r) => <li key={r.id}>{r.says}</li>)}</ul>
        </Fold></Row>
      )}
    </Panel>
  )
}

const range = (l) => (l?.length === 2 ? (l[0] === l[1] ? l[0] : `${l[0]} to ${l[1]}`) : '')

export function MatrixPanel({ ctx, data }) {
  if (!data.matrix.length) return null
  return (
    <Panel title="What the operator's release goes with" sub="Read from the projects' own release notes and version lists. A release that DBCanvas does not know gives no judgement.">
      <div className="space-y-4">
        {data.matrix.map((m) => {
          const r = m.release
          return (
            <div key={m.cluster}>
              <p className="text-[13px]"><b className="font-semibold">{m.label}</b>{m.operator && <> · operator {m.operator}</>}{m.kubernetes && <> · Kubernetes {m.kubernetes}</>}{m.image && <> · <span className={mono}>{m.image}</span></>}</p>
              {r && (
                <dl className="mt-1.5 grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1 text-xs">
                  {r.date && <><dt className="text-muted">Released</dt><dd>{r.date}</dd></>}
                  {r.ends && <><dt className="text-muted">Support ends</dt><dd>{r.ends}</dd></>}
                  {r.kubernetes && <><dt className="text-muted">{r.supported ? 'Kubernetes it supports' : 'Kubernetes it was tested on'}</dt><dd>{r.supported ? r.supported.join(', ') : range(r.kubernetes)}{r.alsoTested ? `; also tested on ${r.alsoTested.join(', ')}` : ''}{r.platforms && <span className="text-muted"> ({Object.entries(r.platforms).map(([k, v]) => `${k} ${range(v)}`).join(', ')})</span>}</dd></>}
                  {r.postgres && <><dt className="text-muted">PostgreSQL</dt><dd>{r.postgres.join(', ')}</dd></>}
                  {r.database && <><dt className="text-muted">Database images</dt><dd className="[overflow-wrap:anywhere]">{r.database.map((t, i) => <span key={t}>{i > 0 && ', '}{r.recommended?.includes(t) ? <b className="font-semibold">{t} (recommended)</b> : t}</span>)}</dd></>}
                  {r.operators && <><dt className="text-muted">Operators beneath</dt><dd>{Object.entries(r.operators).map(([k, v]) => `${k} ${v.join(', ')}`).join(' · ')}</dd></>}
                </dl>
              )}
              <p className="mt-1.5 text-xs text-muted">{m.say} <DocLink href={m.page}>Its source</DocLink></p>
            </div>
          )
        })}
      </div>
    </Panel>
  )
}

