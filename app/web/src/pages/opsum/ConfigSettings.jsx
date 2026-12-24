import { useState } from 'react'
import { plural } from '../../lib/opsShell.js'
import { CiteLink, Nothing, Panel, Pick, Tone, linkCls, mono, tdCls, thCls } from './bits.jsx'

// ConfigSettings: the settings the database itself reported, one column per member, and those on which
// the members do not agree.

export function settingsShown(rows, view, find) {
  const q = find.trim().toLowerCase()
  return rows.filter((r) => (q ? r.name.toLowerCase().includes(q) || r.values.some((v) => v.v.toLowerCase().includes(q)) : view === 'all' || r.differ))
}

export default function ConfigSettings({ ctx, one, find = '', view: start }) {
  const s = one.settings
  const [view, setView] = useState(start || (s?.differ ? 'differ' : 'all'))
  const [more, setMore] = useState(false)
  if (!s) return <Panel title="What the database reported"><Nothing>No summary of a running database is in the capture, so what it really runs with is not known. The collector writes one when it can sign in to the database.</Nothing></Panel>
  const rows = settingsShown(s.rows, view, find)
  const shown = more || find ? rows : rows.slice(0, 40)
  return (
    <Panel title="What the database reported" pad={false} sub={s.how}
      action={s.pods.length > 1 && <div className="flex items-center gap-3 text-xs"><Tone tone={s.differ ? 'warn' : 'good'}>{s.differ ? `${plural(s.differ, 'setting')} differ between the members` : 'The members agree'}</Tone><Pick label="Show" value={view} options={[['differ', 'Where they differ'], ['all', 'All of them']]} onChange={setView} /></div>}>
      {shown.length === 0 && <Nothing>{find ? `No setting has “${find}” in it.` : 'The members agree on every setting.'}</Nothing>}
      {shown.length > 0 && (
        <div className="overflow-x-auto" tabIndex={0} role="group" aria-label="Settings the database reported">
          <table className="w-full min-w-[560px]">
            <thead><tr className="border-b"><th scope="col" className={thCls}>Setting</th>{s.pods.map((p) => <th key={p.name} scope="col" className={thCls}>{p.name}</th>)}</tr></thead>
            <tbody>
              {shown.map((r) => (
                <tr key={`${r.group || ''}/${r.name}`} className="border-b last:border-b-0">
                  <th scope="row" className={`${tdCls} text-left font-normal`}><span className={mono}>{r.name}</span>{r.differ && <Tone tone="warn" className="ml-2 text-[11px]">differs</Tone>}</th>
                  {r.values.map((v, i) => (
                    <td key={i} className={tdCls}>{v.v ? <><span className={`${mono} [overflow-wrap:anywhere]`}>{v.v}</span>{v.from && <span className="block text-[11px] text-muted">{v.from}</span>}<CiteLink ctx={ctx} cite={{ file: s.pods[i].file, line: v.line }} className="block text-[10px]" /></> : <span className="text-muted">not reported</span>}</td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {rows.length > shown.length && <div className="px-4 py-2.5"><button type="button" className={`${linkCls} text-xs`} onClick={() => setMore(true)}>Show all {rows.length} settings</button></div>}
    </Panel>
  )
}
