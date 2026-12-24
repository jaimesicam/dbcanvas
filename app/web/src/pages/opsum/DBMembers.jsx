import { Fragment, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { plural } from '../../lib/opsShell.js'
import { At, Cite, Nothing, ObjLink, Panel, Tone, tdCls, thCls } from './bits.jsx'

// DBMembers: a row per member, in its replica set or shard when there is one. A row opens on the lines
// its state was read from.

const POS = { pxc: 'seqno', ps: 'GTID set', psmdb: 'Last write', pg: 'LSN', pgo: 'LSN', cnpg: 'LSN' }
const LONG = 26 // a value longer than this goes under the row, not into a column

// dbColumns are the cells that every row has room for: at most three that most members have, short ones.
export function dbColumns(members) {
  const seen = new Map()
  for (const m of members) for (const c of m.cells || []) {
    const s = seen.get(c.label) || { n: 0, long: false }
    seen.set(c.label, { n: s.n + 1, long: s.long || String(c.value).length > LONG })
  }
  return [...seen].filter(([, s]) => !s.long && s.n * 2 > members.length).slice(0, 3).map(([l]) => l)
}

// dbGroups puts the members under their replica set or shard, in the order they came.
export function dbGroups(members) {
  const out = []
  for (const m of members) {
    const g = out.find((x) => x.name === (m.group || ''))
    if (g) g.members.push(m)
    else out.push({ name: m.group || '', members: [m] })
  }
  return out
}

function Detail({ ctx, m }) {
  const cells = m.cells || []
  return (
    <div className="space-y-3 rounded-lg border bg-bg p-3">
      <dl className="grid gap-x-6 gap-y-2 text-xs sm:grid-cols-2">
        <div><dt className="text-muted">Where the state was read</dt><dd>{m.how || 'not recorded'}{m.at > 0 && <>, at <At ctx={ctx} ms={m.at} /></>}</dd></div>
        {m.pos?.length > LONG && <div><dt className="text-muted">Position</dt><dd className="font-mono text-[11px] [overflow-wrap:anywhere]">{m.pos}</dd></div>}
        {cells.map((c, i) => (
          <div key={`${c.label}${i}`}><dt className="text-muted">{c.label}{c.cite?.at > 0 && <>, <At ctx={ctx} ms={c.cite.at} /></>}</dt>
            <dd className="[overflow-wrap:anywhere]">{c.tone && c.tone !== 'none' ? <Tone tone={c.tone}>{ctx.fmt.inZone(c.value)}</Tone> : ctx.fmt.inZone(c.value)}{c.hint && <span className="block text-muted">{ctx.fmt.inZone(c.hint)}</span>}</dd></div>
        ))}
      </dl>
      {(m.cites || []).map((c, i) => <Cite key={i} ctx={ctx} cite={c} />)}
      {cells.filter((c) => c.cite?.file).map((c, i) => <Cite key={`c${i}`} ctx={ctx} cite={c.cite} links={false} />)}
      {!m.cites?.length && !cells.some((c) => c.cite?.file) && <p className="text-xs text-muted">No line of the capture says more about it.</p>}
    </div>
  )
}

function Rows({ ctx, m, has, cols, span, open, onOpen }) {
  const pos = m.pos || ''
  return (
    <Fragment>
      <tr className={`border-b last:border-b-0 ${open ? 'bg-surface2/40' : ''}`}>
        <td className={`${tdCls} pl-2`}>
          <span className="flex items-start gap-1">
            <button type="button" aria-expanded={open} aria-label={`${open ? 'Close' : 'Open'} the evidence of ${m.name}`} onClick={onOpen} className="rounded p-0.5 text-muted hover:bg-surface2 hover:text-fg">
              <Icon.Chevron size={13} aria-hidden="true" className={`transition-transform ${open ? '' : '-rotate-90'}`} />
            </button>
            <span className="whitespace-nowrap font-medium">{m.obj ? <ObjLink ctx={ctx} obj={m.obj}>{m.name}</ObjLink> : m.name}</span>
          </span>
        </td>
        {has.role && <td className={tdCls}>{m.role}</td>}
        <td className={tdCls}><Tone tone={m.tone} title={m.how}>{m.state}</Tone></td>
        <td className={`${tdCls} text-muted`}>{m.pod}</td>
        {has.pos && <td className={`${tdCls} font-mono text-[11px]`}>{pos.length > LONG ? <span className="block max-w-44 truncate" title={pos}>{pos}</span> : pos}</td>}
        {has.lag && <td className={tdCls}>{m.lag}</td>}
        {cols.map((l) => { const c = m.cells?.find((x) => x.label === l); return <td key={l} className={tdCls} title={c?.hint || undefined}>{c ? (c.tone && c.tone !== 'none' ? <Tone tone={c.tone}>{ctx.fmt.inZone(c.value)}</Tone> : ctx.fmt.inZone(c.value)) : ''}</td> })}
        {has.version && <td className={`${tdCls} font-mono text-[11px]`}>{m.version}</td>}
      </tr>
      {open && <tr className="border-b bg-surface2/40 last:border-b-0"><td colSpan={span} className="px-3 pb-3 pt-1"><Detail ctx={ctx} m={m} /></td></tr>}
    </Fragment>
  )
}

export default function DBMembers({ ctx, v, start = '' }) {
  const [open, setOpen] = useState(start)
  const all = v.members || []
  const shown = all.filter((m) => !m.obj || ctx.matches(m.obj))
  const has = Object.fromEntries(['role', 'pos', 'lag', 'version'].map((k) => [k, shown.some((m) => m[k])]))
  const cols = dbColumns(shown)
  const groups = dbGroups(shown)
  const span = 3 + Object.values(has).filter(Boolean).length + cols.length
  const hidden = all.length - shown.length
  return (
    <Panel title="Members" sub="The database’s own word for each member, beside Kubernetes’ word for its pod. Open a row for the lines it was read from." pad={false}>
      {!shown.length && <Nothing>{hidden ? 'The chips at the top hide every member.' : 'The capture holds no member of this cluster.'}</Nothing>}
      {shown.length > 0 && (
        <div className="overflow-x-auto">
          <table className="w-full min-w-[820px]">
            <thead>
              <tr className="border-b">
                <th scope="col" className={`${thCls} pl-7`}>Member</th>
                {has.role && <th scope="col" className={thCls}>Role</th>}
                <th scope="col" className={thCls}>The database says</th>
                <th scope="col" className={thCls}>Kubernetes says</th>
                {has.pos && <th scope="col" className={thCls}>{POS[v.engine] || 'Position'}</th>}
                {has.lag && <th scope="col" className={thCls}>Behind</th>}
                {cols.map((l) => <th key={l} scope="col" className={thCls}>{l}</th>)}
                {has.version && <th scope="col" className={thCls}>Version</th>}
              </tr>
            </thead>
            {groups.map((g) => (
              <tbody key={g.name}>
                {g.name && <tr className="border-b bg-surface2/60"><th scope="rowgroup" colSpan={span} className="px-3 py-1.5 text-left text-xs font-semibold">{g.name} <span className="font-normal text-muted">{plural(g.members.length, 'member')}</span></th></tr>}
                {g.members.map((m) => { const id = `${g.name}/${m.name}`; return <Rows key={id} ctx={ctx} m={m} has={has} cols={cols} span={span} open={open === id} onOpen={() => setOpen((o) => (o === id ? '' : id))} /> })}
              </tbody>
            ))}
          </table>
        </div>
      )}
      {hidden > 0 && shown.length > 0 && <p className="border-t px-4 py-2 text-xs text-muted">{plural(hidden, 'member')} hidden by the chips at the top.</p>}
    </Panel>
  )
}
