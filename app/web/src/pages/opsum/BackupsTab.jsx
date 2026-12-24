import { useState } from 'react'
import { SECRETS } from '../../lib/opsBackups.js'
import BackupStrip, { StripLegend } from './BackupStrip.jsx'
import { BackupRuns, Restores } from './BackupRuns.jsx'
import { Cite, Fold, Loaded, ObjLink, Panel, Row, Tone, Trust, linkCls, tdCls, thCls } from './bits.jsx'
import useTab from './useTab.js'

// BackupsTab { ctx }: the newest moment that can be restored first, then how far point-in-time recovery
// reaches, each schedule as a calendar, every backup with its reason, the restores and the storages.

const labelOf = (ctx, id) => ctx.report?.clusters?.find((c) => c.id === id)?.label || id

function Newest({ ctx, n, many }) {
  return (
    <Row>
      <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1">
        {many && <span className="w-full text-xs text-muted">{labelOf(ctx, n.cluster)}</span>}
        <Tone tone={n.tone} className="text-lg font-semibold">{n.at > 0 ? ctx.fmt.dateTime(n.at) : 'Nothing to restore from'}</Tone>
        {n.at > 0 && <span className="text-xs text-muted">{ctx.fmt.ago(n.at)}</span>}
        <Trust trust={n.trust} />
      </div>
      <p className="mt-0.5">{ctx.fmt.inZone(n.text)}</p>
      {n.why && <p className="mt-0.5 text-warning">{ctx.fmt.inZone(n.why)}</p>}
      {n.oldest > 0 && n.oldest !== n.base && <p className="mt-0.5 text-xs text-muted">The oldest backup in the capture is from {ctx.fmt.dateTime(n.oldest)}.</p>}
      <Fold title="How this is known" className="mt-1 text-muted"><div className="space-y-3">{(n.cites || []).map((c, i) => <Cite key={i} ctx={ctx} cite={c} />)}</div></Fold>
    </Row>
  )
}

function Pitr({ ctx, p, many }) {
  const say = ctx.fmt.inZone
  return (
    <Row>
      {many && <div className="text-xs text-muted">{labelOf(ctx, p.cluster)}</div>}
      <div className="flex flex-wrap items-baseline gap-x-3"><Tone tone={p.tone}>{say(p.text)}</Tone>{p.enabled && <Trust trust={p.trust} />}</div>
      {p.working && <p className="mt-0.5 text-xs text-muted">{say(p.working)} {p.worker && <ObjLink ctx={ctx} obj={p.worker} />}</p>}
      {p.gaps.length > 0 && (
        <ul className="mt-2 space-y-1.5">
          {p.gaps.map((g, i) => (
            <li key={i} className="border-l-2 border-dashed border-warning pl-3 text-xs">
              <div className="font-semibold">Gap {g.from > 0 ? `from ${ctx.fmt.dateTime(g.from)}` : ''} {g.to > 0 ? `to ${ctx.fmt.dateTime(g.to)}` : 'and still open'} <Trust trust={g.trust} /></div>
              <div>{say(g.text)}</div>
              {g.cite && <Fold title="Where this was read" className="text-muted"><Cite ctx={ctx} cite={g.cite} links={false} /></Fold>}
            </li>
          ))}
        </ul>
      )}
    </Row>
  )
}

function Storages({ ctx, list, many }) {
  const [open, setOpen] = useState('')
  return (
    <Panel title="Storages" sub="Where backups go, and whether the Secret each needs is known to exist." pad={false}>
      <div className="overflow-x-auto">
        <table className="w-full min-w-[680px]">
          <thead><tr className="border-b">{['Storage', 'Place', 'Secret', 'Used by', 'Backups'].map((h, i) => <th key={h} className={`${thCls} ${i ? '' : 'pl-4'}`}>{h}</th>)}</tr></thead>
          <tbody>
            {list.map((s) => {
              const id = `${s.cluster}/${s.name}`
              const [tone, word] = SECRETS[s.secretState] || SECRETS.unknown
              return (
                <tr key={id} className="border-b last:border-b-0">
                  <td className={`${tdCls} pl-4`}>
                    <span className="font-medium">{s.name}</span>{many && <span className="block text-[11px] text-muted">{labelOf(ctx, s.cluster)}</span>}
                    {!s.defined && <div><Tone tone="bad">named, and defined nowhere</Tone></div>}
                    <button type="button" aria-expanded={open === id} className={`block text-[11px] ${linkCls}`} onClick={() => setOpen(open === id ? '' : id)}>{open === id ? 'Hide the source' : 'Source'}</button>
                    {open === id && <div className="mt-1 max-w-lg space-y-2">{(s.cites || []).map((c, i) => <Cite key={i} ctx={ctx} cite={c} links={false} />)}</div>}
                  </td>
                  <td className={`${tdCls} [overflow-wrap:anywhere]`}>{[s.type, s.place].filter(Boolean).join(': ')}</td>
                  <td className={tdCls}>{s.secret ? <><span className="font-mono text-[11px] [overflow-wrap:anywhere]">{s.secret}</span><div><Tone tone={tone}>{word}</Tone></div><span className="block text-[11px] text-muted">{ctx.fmt.inZone(s.secretWhy)}</span></> : <span className="text-muted">none is named</span>}</td>
                  <td className={tdCls}>{s.usedBy.length ? s.usedBy.join(', ') : <span className="text-muted">nothing</span>}</td>
                  <td className={tdCls}>{s.ok + s.failed === 0 ? <span className="text-muted">none finished</span> : <>{s.ok > 0 && <div><Tone tone="good">{s.ok} succeeded, last {ctx.fmt.short(s.lastOk)}</Tone></div>}{s.failed > 0 && <div><Tone tone="bad">{s.failed} failed, last {ctx.fmt.short(s.lastFailed)}</Tone></div>}</>}</td>
                </tr>
              )
            })}
          </tbody>
        </table>
      </div>
    </Panel>
  )
}

export function BackupsView({ ctx, v, start = '' }) {
  const [open, setOpen] = useState(start)
  // A backup is of a whole cluster: of the chips, only the namespace says anything about it.
  const { ns, node, pod } = ctx.filters || {}
  const ofNS = (x) => !ns || !x.obj?.ns || x.obj.ns === ns
  const runs = v.runs.filter(ofNS)
  const backups = runs.filter((r) => !r.restore), restores = runs.filter((r) => r.restore)
  const schedules = v.schedules.filter(ofNS)
  const many = v.newest.length > 1
  const show = (id) => {
    setOpen(id)
    if (typeof document !== 'undefined') setTimeout(() => document.getElementById(`run-${id}`)?.scrollIntoView({ block: 'center', behavior: 'smooth' }), 50)
  }
  return (
    <div className="space-y-4" data-ops-backups>
      <p className="text-[13px]"><Tone tone={v.tone}>{ctx.fmt.inZone(v.lead)}</Tone></p>
      {(node || pod) && <p className="text-xs text-muted">Backups are of a whole cluster, so the node and pod chips change nothing here.</p>}
      {v.notes.map((x) => <p key={x} className="text-xs text-warning">{x}.</p>)}
      {v.newest.length > 0 && <Panel title="The newest moment that can be restored" pad={false}>{v.newest.map((n) => <Newest key={n.cluster} ctx={ctx} n={n} many={many} />)}</Panel>}
      {v.pitr.length > 0 && <Panel title="Point-in-time recovery" sub="Between two backups, the saved changes of the database allow any moment to be restored, as long as none is missing." pad={false}>{v.pitr.map((p) => <Pitr key={p.cluster} ctx={ctx} p={p} many={many} />)}</Panel>}
      <Panel title="Schedules" sub="Each day a backup was due, and what became of it. Pick a day to see its runs." pad={false}>
        {!schedules.some((s) => s.kind !== 'hand') && <Row>No schedule is set, so no backup is taken by itself.</Row>}
        {schedules.length > 0 && <><div className="border-b px-4 py-2"><StripLegend /></div>{schedules.map((s) => <BackupStrip key={s.id} ctx={ctx} s={s} onRun={show} />)}</>}
      </Panel>
      <BackupRuns ctx={ctx} runs={backups} open={open} setOpen={setOpen} many={many} />
      <Restores ctx={ctx} runs={restores} open={open} setOpen={setOpen} many={many} />
      {v.storages.length > 0 && <Storages ctx={ctx} list={v.storages} many={many} />}
    </div>
  )
}

export default function BackupsTab({ ctx }) {
  const tab = useTab(ctx, 'backups')
  return <Loaded tab={tab} what="the backups">{(v) => <BackupsView ctx={ctx} v={v} />}</Loaded>
}
