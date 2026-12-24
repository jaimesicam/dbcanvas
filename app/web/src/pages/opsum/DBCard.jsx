import { Icon } from '../../components/Icons.jsx'
import { Button } from '../../components/ui.jsx'
import { plural } from '../../lib/opsShell.js'
import { ObjLink, Panel, Tone, linkCls, tdCls, thCls } from './bits.jsx'

const POS = { pxc: 'seqno', psmdb: 'optime', pg: 'LSN', pgo: 'LSN', cnpg: 'LSN' }

// DBCard: the database's own view, in short. The Database tab has the rest.
export default function DBCard({ ctx }) {
  const db = ctx.report.db
  if (!db) return null
  const members = db.members.filter((m) => !m.obj || ctx.matches(m.obj))
  const cell = members.find((m) => m.cells?.length)?.cells[0]?.label
  const odd = (db.joins || []).filter((j) => j.tone === 'bad' || j.tone === 'warn')
  const has = (k) => members.some((m) => m[k])
  return (
    <Panel title="The database’s own view" sub={db.title} pad={false} action={<Button size="sm" variant="ghost" onClick={() => ctx.setTab('database')}>All of it <Icon.Arrow size={13} /></Button>}>
      {db.lead && <p className="px-4 pt-3 text-[13px]"><Tone tone={db.tone}>{ctx.fmt.inZone(db.lead)}</Tone></p>}
      {members.length > 0 && (
        <div className="overflow-x-auto pt-1.5">
          <table className="w-full min-w-[380px]">
            <thead><tr className="border-b"><th className={`${thCls} pl-4`}>Member</th><th className={thCls}>State</th>{has('role') && <th className={thCls}>Role</th>}{has('pos') && <th className={thCls}>{POS[db.engine] || 'Position'}</th>}{cell && <th className={thCls}>{cell}</th>}</tr></thead>
            <tbody>
              {members.map((m) => (
                <tr key={`${m.group || ''}/${m.name}`} className="border-b last:border-b-0">
                  <td className={`${tdCls} pl-4 font-medium`}>{m.obj ? <ObjLink ctx={ctx} obj={m.obj}>{m.name}</ObjLink> : m.name}{m.group && <span className="block text-[11px] font-normal text-muted">{m.group}</span>}</td>
                  <td className={tdCls}><Tone tone={m.tone} title={m.how}>{m.state}</Tone></td>
                  {has('role') && <td className={tdCls}>{m.role}</td>}
                  {has('pos') && <td className={`${tdCls} max-w-40 truncate font-mono text-[11px]`} title={m.pos}>{m.pos}</td>}
                  {cell && <td className={`${tdCls} text-muted`}>{m.cells?.find((c) => c.label === cell)?.value || ''}</td>}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <div className="space-y-1 px-4 py-2.5 text-xs text-muted">
        {odd.length > 0 && <p>{plural(odd.length, 'place')} where Kubernetes and the database do not say the same. <button type="button" className={linkCls} onClick={() => ctx.setTab('database')}>Compare the two</button></p>}
        {db.recover && <p>{ctx.fmt.inZone(db.recover.why)} <button type="button" className={linkCls} onClick={() => ctx.setTab('database')}>Recovery steps for this operator</button></p>}
        {db.note && <p>{ctx.fmt.inZone(db.note)}</p>}
      </div>
    </Panel>
  )
}
