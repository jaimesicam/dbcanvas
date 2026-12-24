import { useState } from 'react'
import { GAPS, barsOf, levelOf, messageParts, seriesName } from '../../lib/opsOperator.js'
import { plural } from '../../lib/opsShell.js'
import OperatorCode from './OperatorCode.jsx'
import { At, Cite, CiteLink, Cmd, Fold, Nothing, ObjLink, Panel, Row, Tone, Trust, linkCls, mono, tdCls, thCls } from './bits.jsx'

// The parts of the Operator tab: its health, its passes, one message, what it manages, what nobody does.

// Bars: how often, from the first line of the log to the capture. bad is the share that failed.
export function Bars({ ctx, bars, bad = null, from, to, what }) {
  const h = barsOf(bars)
  if (!h.length) return null
  const step = (to - from) / h.length
  const first = bars.findIndex((n) => n > 0), last = bars.length - 1 - [...bars].reverse().findIndex((n) => n > 0)
  const label = first < 0 ? `No ${what}` : `${what}: from ${ctx.fmt.time(from + first * step, { seconds: false })} to ${ctx.fmt.time(from + (last + 1) * step, { seconds: false })}, at most ${Math.max(...bars)} in ${Math.max(1, Math.round(step / 1000))} s`
  return (
    <span role="img" aria-label={label} title={label} className="flex h-6 min-w-24 flex-1 items-end gap-px rounded-sm bg-surface2/50">
      {h.map((n, i) => {
        const b = bad && bars[i] ? Math.round((n * (bad[i] || 0)) / bars[i]) : 0
        return (
          <span key={i} className="flex h-full min-w-0 flex-1 flex-col justify-end">
            {n - b > 0 && <span style={{ height: `${n - b}%` }} className="block bg-primary/60" />}
            {b > 0 && <span style={{ height: `${b}%` }} className="block bg-danger" />}
          </span>
        )
      })}
    </span>
  )
}

export function Health({ ctx, op }) {
  return (
    <Panel title={`${op.label}${op.version ? ` ${op.version}` : ''}`}
      sub={op.obj ? <ObjLink ctx={ctx} obj={op.obj} /> : op.deploy ? <ObjLink ctx={ctx} obj={op.deploy} kind /> : null}
      action={<Tone tone={op.tone} className="text-xs font-semibold">{{ good: 'Well', warn: 'Take note', bad: 'Not well', none: 'Not in the capture' }[op.tone]}</Tone>}>
      <p className="text-[13px]">{ctx.fmt.inZone(op.lead)}</p>
      <dl className="mt-3 grid grid-cols-1 gap-x-6 gap-y-3 sm:grid-cols-2 xl:grid-cols-3">
        {op.health.map((f) => (
          <div key={f.label} className="min-w-0 text-xs">
            <dt className="text-muted">{f.label}</dt>
            <dd className="mt-0.5">{f.tone ? <Tone tone={f.tone}>{ctx.fmt.inZone(f.value)}</Tone> : ctx.fmt.inZone(f.value)}
              {f.hint && <span className="block text-muted">{f.hint}</span>}
              <CiteLink ctx={ctx} cite={f.cite} className="block" />
            </dd>
          </div>
        ))}
        <div className="min-w-0 text-xs">
          <dt className="text-muted">Where it looks</dt>
          <dd className="mt-0.5">{op.watches.text}<CiteLink ctx={ctx} cite={op.watches.cite} className="block" /></dd>
        </div>
      </dl>
    </Panel>
  )
}

function PassRow({ ctx, op, p, onGroup }) {
  const more = [...(p.streaks || []).slice(p.streaks?.[0]?.now ? 1 : 0), ...(p.gaps || [])]
  const now = p.streaks?.[0]?.now ? p.streaks[0] : null
  return (
    <tr className="border-b last:border-b-0">
      <td className={tdCls}><ObjLink ctx={ctx} obj={p.obj} /><span className="block text-[11px] text-muted" title={`Controller ${p.controller}`}>{p.obj?.kind} · {seriesName(p)}</span></td>
      <td className={`${tdCls} text-right tabular-nums`}>{p.passes.toLocaleString('en-US')}</td>
      <td className={`${tdCls} text-right tabular-nums ${p.failed + (p.erred || 0) ? 'text-danger' : 'text-muted'}`}>{(p.failed + (p.erred || 0)).toLocaleString('en-US')}</td>
      <td className={`${tdCls} text-muted`}>{p.every || 'too few to say'}</td>
      <td className={`${tdCls} min-w-40`}><Bars ctx={ctx} bars={p.bars} bad={p.badBars} from={op.from} to={op.to} what="passes" /></td>
      <td className={`${tdCls} min-w-64`}>
        <Tone tone={p.tone} className="items-start [&>span:first-child]:mt-1"><span>{ctx.fmt.inZone(p.text)}</span></Tone>
        {now?.group && <button type="button" className={`${linkCls} block text-xs`} onClick={() => onGroup(now.group)}>Show the error</button>}
        {more.length > 0 && (
          <Fold className="mt-1" title={<span className="text-xs">{plural(more.length, 'earlier stretch', 'earlier stretches')}</span>}>
            <ul className="space-y-1">{more.map((s, i) => (
              <li key={i}>{ctx.fmt.inZone(s.text)} {s.group && <button type="button" className={linkCls} onClick={() => onGroup(s.group)}>Show the error</button>}</li>
            ))}</ul>
          </Fold>
        )}
      </td>
    </tr>
  )
}

export function Passes({ ctx, op, onGroup }) {
  const [all, setAll] = useState(false)
  const rows = op.passes.filter((p) => ctx.matches(p.obj))
  const shown = all ? rows : rows.slice(0, 8)
  if (!op.passes.length && !op.passNote) return null
  return (
    <Panel pad={false} title="Passes" sub={`A pass is the operator looking at one resource and putting right what differs. ${op.passNote || ''}`}>
      {!rows.length ? (op.passes.length > 0 && <Nothing>No pass is about what the chips above show.</Nothing>) : (
        <div className="overflow-x-auto">
          <table className="w-full">
            <thead><tr className="border-b">{['About', 'Passes', 'With an error', 'How often', 'Over time', 'What it shows'].map((h, i) => <th key={h} scope="col" className={`${thCls} ${i === 1 || i === 2 ? 'text-right' : ''}`}>{h}</th>)}</tr></thead>
            <tbody>{shown.map((p) => <PassRow key={`${p.controller} ${p.obj?.kind}/${p.obj?.ns}/${p.obj?.name}`} ctx={ctx} op={op} p={p} onGroup={onGroup} />)}</tbody>
          </table>
        </div>
      )}
      {rows.length > 8 && <button type="button" className={`${linkCls} px-4 py-2 text-xs`} onClick={() => setAll((v) => !v)}>{all ? 'Show fewer' : `Show ${rows.length - 8} more`}</button>}
    </Panel>
  )
}

export function Message({ text }) {
  return messageParts(text).map((p, i) => (p.gap ? <span key={i} title={GAPS[p.t]} className="rounded bg-surface2 px-0.5 text-muted">{p.t}</span> : <span key={i}>{p.t}</span>))
}

export function MessageRow({ ctx, op, g, top, open: start = false }) {
  const [code, setCode] = useState(false)
  const [tone, word] = levelOf(g.level)
  return (
    <li id={`ops-msg-${g.id}`} className={`border-b px-4 py-2.5 last:border-b-0 ${start ? 'bg-primary/5' : ''}`}>
      <div className="flex items-start gap-3 text-xs">
        <Tone tone={tone} className="shrink-0 font-semibold">{word}</Tone>
        <span className={`${mono} min-w-0 flex-1 leading-[18px] [overflow-wrap:anywhere]`}><Message text={g.message} /></span>
        <span className="shrink-0 font-mono" title={plural(g.count, 'line')}>×{g.count.toLocaleString('en-US')}</span>
      </div>
      <div className="mt-1.5 flex items-center gap-4">
        <span aria-hidden="true" className="h-1 w-40 shrink-0 rounded-full bg-surface2"><span className={`block h-1 rounded-full ${tone === 'bad' ? 'bg-danger' : tone === 'warn' ? 'bg-warning' : 'bg-primary/60'}`} style={{ width: `${Math.max(1, (g.count / top) * 100)}%` }} /></span>
        <Bars ctx={ctx} bars={g.bars} bad={tone === 'bad' ? g.bars : null} from={op.from} to={op.to} what="lines" />
      </div>
      <div className="mt-1 flex flex-wrap items-baseline gap-x-3 gap-y-1 text-[11px] text-muted">
        {g.count > 1 ? <span>first <At ctx={ctx} ms={g.first} />, last <At ctx={ctx} ms={g.last} /></span> : <span>once, <At ctx={ctx} ms={g.last} /></span>}
        {g.backoff && <span className={g.ongoing ? 'font-semibold text-fg' : ''}>{g.backoff}{g.ongoing ? ', still so at the capture' : ''}</span>}
        {g.obj && <span>about <ObjLink ctx={ctx} obj={g.obj} kind /></span>}
        {(g.values || []).slice(0, 4).map((v) => <span key={v.name} className="[overflow-wrap:anywhere]">{v.name}: {v.values.slice(0, 3).join(', ')}{v.n > 3 ? ` and ${v.n - 3} more` : ''}</span>)}
        {g.frame && <span>from <span className="font-mono text-fg">{g.frame.func}</span></span>}
      </div>
      <div className="mt-1 flex flex-wrap items-baseline gap-x-4 gap-y-1 text-xs">
        <button type="button" aria-expanded={code} className={linkCls} onClick={() => setCode((v) => !v)}>{code ? 'Close the code' : 'Open the code that writes it'}</button>
        {g.last > 0 && <button type="button" className={linkCls} onClick={() => ctx.openTime(g.last)}>Show on the timeline</button>}
        <CiteLink ctx={ctx} cite={g.cite} />
      </div>
      {g.stack?.length > 0 && (
        <Fold className="mt-1" title={<span className="text-xs">{g.frame ? `Stack trace, from ${g.frame.file}:${g.frame.line}` : 'Stack trace, only library code'}</span>}>
          <pre tabIndex={0} className={`${mono} overflow-x-auto rounded-lg bg-surface2/60 px-3 py-2 leading-[17px]`}>{g.stack.join('\n')}</pre>
        </Fold>
      )}
      {code && <OperatorCode ctx={ctx} op={op} g={g} />}
    </li>
  )
}

function OwnedRow({ ctx, o }) {
  return (
    <Row className="flex flex-wrap items-start gap-x-4 gap-y-1">
      <span className="min-w-48"><ObjLink ctx={ctx} obj={o.obj} /><span className="block text-[11px] text-muted">{o.obj.kind} · {o.obj.ns}</span></span>
      <span className="min-w-24 text-xs">{o.state ? `says ${o.state}` : 'says nothing'}</span>
      <span className="min-w-64 flex-1 text-xs"><Tone tone={o.tone} className="items-start [&>span:first-child]:mt-1"><span>{ctx.fmt.inZone(o.text)}</span></Tone>
        {o.lastGood > 0 && <span className="mt-0.5 block text-muted">Last pass in the log without an error: <At ctx={ctx} ms={o.lastGood} /></span>}
        <span className="flex flex-wrap gap-x-3">{o.cites.map((x, i) => <CiteLink key={i} ctx={ctx} cite={x} />)}</span>
      </span>
    </Row>
  )
}

export function Owned({ ctx, op }) {
  const rows = op.owns.filter((o) => ctx.matches(o.obj))
  const main = rows.filter((o) => o.database), rest = rows.filter((o) => !o.database)
  return (
    <Panel pad={false} title="What it manages" sub="When it last wrote to each. A status that does not change is not written again, so an old one is no fault by itself.">
      {!rows.length && <Nothing>{op.owns.length ? 'Nothing it manages passes the chips above.' : 'The capture holds no resource that this operator manages.'}</Nothing>}
      {main.map((o) => <OwnedRow key={`${o.obj.kind}/${o.obj.ns}/${o.obj.name}`} ctx={ctx} o={o} />)}
      {rest.length > 0 && (
        <div className="px-4 py-2.5">
          <Fold title={plural(rest.length, 'backup, restore or other resource', 'backups, restores and other resources')} open={!main.length}>
            <div className="-mx-4">{rest.map((o) => <OwnedRow key={`${o.obj.kind}/${o.obj.ns}/${o.obj.name}`} ctx={ctx} o={o} />)}</div>
          </Fold>
        </div>
      )}
    </Panel>
  )
}

export function Unserved({ ctx, rows }) {
  return (
    <Panel pad={false} title="Resources no operator looks after" sub="Nothing happens to these, whatever is written in them.">
      {rows.map((u) => (
        <Row key={`${u.obj.kind}/${u.obj.ns}/${u.obj.name}`}>
          <div className="flex flex-wrap items-baseline gap-x-3"><Tone tone="bad"><ObjLink ctx={ctx} obj={u.obj} kind /></Tone><span className="text-xs text-muted">{u.obj.ns}</span><Trust trust={u.trust} /></div>
          <p className="mt-1">{u.text}</p>
          {u.next && <div className="mt-1.5 text-xs"><b className="font-semibold">{u.next.title}.</b> {u.next.text}<Cmd ctx={ctx} text={u.next.cmd} /></div>}
          <Fold className="mt-2" title={<span className="text-xs">Where this is written</span>}><div className="space-y-3">{u.cites.map((x, i) => <Cite key={i} ctx={ctx} cite={x} />)}</div></Fold>
        </Row>
      ))}
    </Panel>
  )
}
