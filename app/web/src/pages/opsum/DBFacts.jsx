import { useState } from 'react'
import { plural } from '../../lib/opsShell.js'
import { At, Cite, CiteLink, Cmd, Fold, ObjLink, Panel, Row, Tone, linkCls } from './bits.jsx'

// The parts of the Database tab under its members: groups, the two views read together, single facts,
// and what each rule compared.

// Hint: a sentence under a value. One that ends in a command gets the command by itself, to copy.
function Hint({ ctx, text }) {
  if (!text) return null
  const m = /^(.*?:) (kubectl .*)$/s.exec(text)
  if (!m) return <span className="block text-muted">{ctx.fmt.inZone(text)}</span>
  return <div className="text-muted">{m[1]}<Cmd ctx={ctx} text={m[2]} className="text-fg" /></div>
}

export function DBGroups({ ctx, v }) {
  if (!v.groups?.length) return null
  return (
    <Panel title="Groups" sub="Which members work together, as they say it themselves." pad={false}>
      {v.groups.map((g, i) => (
        <Row key={`${g.name}${i}`}>
          <div className="flex flex-wrap items-baseline gap-x-3 gap-y-0.5"><Tone tone={g.tone} className="font-semibold">{g.name}</Tone><span className="min-w-0 flex-[1_1_240px] text-xs [overflow-wrap:anywhere]">{ctx.fmt.inZone(g.text)}</span></div>
        </Row>
      ))}
    </Panel>
  )
}

const WORD = { bad: 'Wrong', warn: 'Take note', good: 'Fine', none: 'Note' }

function Join({ ctx, j, start }) {
  const [open, setOpen] = useState(start)
  return (
    <Row>
      <div className="grid gap-x-4 gap-y-1 md:grid-cols-[minmax(130px,1fr)_minmax(140px,1.2fr)_minmax(140px,1.2fr)_minmax(200px,2.4fr)]">
        <div className="min-w-0"><Tone tone={j.tone} className="text-xs font-semibold">{WORD[j.tone] || WORD.none}</Tone>{j.obj && <div className="text-xs"><ObjLink ctx={ctx} obj={j.obj} /></div>}</div>
        <div className="min-w-0 text-xs [overflow-wrap:anywhere]"><span className="block text-[11px] text-muted">Kubernetes says</span>{ctx.fmt.inZone(j.k8s)}</div>
        <div className="min-w-0 text-xs [overflow-wrap:anywhere]"><span className="block text-[11px] text-muted">The database says</span>{ctx.fmt.inZone(j.db)}</div>
        <div className="min-w-0"><span className="block text-[11px] text-muted">Read together</span>{ctx.fmt.inZone(j.reading)}
          {j.cites?.length > 0 && <button type="button" aria-expanded={open} className={`${linkCls} mt-1 block text-xs`} onClick={() => setOpen((o) => !o)}>{open ? 'Hide the lines' : `Show the ${plural(j.cites.length, 'line')} behind it`}</button>}
        </div>
      </div>
      {open && <div className="mt-3 space-y-3">{j.cites.map((c, i) => <Cite key={i} ctx={ctx} cite={c} />)}</div>}
    </Row>
  )
}

export function DBJoins({ ctx, v, start = false }) {
  const all = v.joins || []
  const shown = all.filter((j) => !j.obj || ctx.matches(j.obj))
  if (!all.length) return null
  return (
    <Panel title="Two views read together" sub="Where Kubernetes and the database do not fit together, and what that means." pad={false}>
      {shown.map((j, i) => <Join key={`${j.rule}/${j.obj?.name}/${i}`} ctx={ctx} j={j} start={start} />)}
      {!shown.length && <Row className="text-xs text-muted">The chips at the top hide {plural(all.length, 'row')}.</Row>}
    </Panel>
  )
}

export function DBFacts({ ctx, v }) {
  const facts = v.facts || [], links = v.links || []
  if (!facts.length && !links.length) return null
  return (
    <Panel title="Facts" sub="Single things the capture says about this database, with the line of each." pad={false}>
      {facts.map((f, i) => (
        <Row key={`${f.label}${i}`}>
          <div className="grid gap-x-4 gap-y-0.5 md:grid-cols-[minmax(150px,1fr)_minmax(200px,3fr)]">
            <div className="text-xs text-muted">{f.label}</div>
            <div className="min-w-0 text-xs [overflow-wrap:anywhere]">
              {f.tone ? <Tone tone={f.tone}>{ctx.fmt.inZone(f.value)}</Tone> : ctx.fmt.inZone(f.value)}
              {f.cite?.at > 0 && <span className="text-muted">, <At ctx={ctx} ms={f.cite.at} /></span>}
              <Hint ctx={ctx} text={f.hint} />
              <CiteLink ctx={ctx} cite={f.cite} className="block" />
            </div>
          </div>
        </Row>
      ))}
      {links.map((f, i) => (
        <Row key={`l${i}`} className="text-xs">{/^https:\/\//.test(f.value) ? <a href={f.value} target="_blank" rel="noreferrer" className="font-medium text-primary hover:underline">{f.label}</a> : <><span className="text-muted">{f.label}</span> {f.value}</>}</Row>
      ))}
    </Panel>
  )
}

// DBChecks says what the rules behind "two views" looked at: a rule that could not look is not a good sign.
export function DBChecks({ ctx, v }) {
  const list = v.checks || []
  if (!list.length) return null
  const fine = list.filter((f) => f.tone === 'good').length, blind = list.filter((f) => f.tone === 'none').length
  const note = [fine && `${fine} fine`, list.length - fine - blind && `${list.length - fine - blind} to look at`, blind && `${blind} could not be checked`].filter(Boolean).join(', ')
  return (
    <Panel>
      <Fold title="What was compared with Kubernetes’ view" note={note}>
        <ul className="space-y-1.5">
          {list.map((f) => (
            <li key={f.label} className="grid gap-x-4 gap-y-0.5 text-xs md:grid-cols-[minmax(150px,1fr)_minmax(200px,2fr)]">
              <span className="text-muted">{f.label}</span>
              <div className="min-w-0 [overflow-wrap:anywhere]"><Tone tone={f.tone}>{ctx.fmt.inZone(f.value)}</Tone><Hint ctx={ctx} text={f.hint} /></div>
            </li>
          ))}
        </ul>
      </Fold>
    </Panel>
  )
}
