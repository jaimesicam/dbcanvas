import { useMemo, useState } from 'react'
import { plural } from '../../lib/opsShell.js'
import { CiteLink, Nothing, ObjLink, Panel, Pick, Tone, linkCls, mono, tdCls, thCls } from './bits.jsx'
import { DocLink } from './ConfigLint.jsx'

// ConfigRows: the custom resource as a form of what was set, beside what the release's own cr.yaml has.

export const STATES = {
  same: ['none', 'As in cr.yaml'],
  changed: ['change', 'Changed'],
  set: ['none', 'Set here'],
  absent: ['none', 'Not set here'],
}
export const VIEWS = [['notable', 'What differs or is judged'], ['set', 'Everything that is set'], ['absent', 'What cr.yaml has and is not set here'], ['judged', 'Only what is judged'], ['all', 'All of it']]

export function rowsShown(rows, view, find) {
  const q = find.trim().toLowerCase()
  const known = rows.some((r) => r.state === 'same' || r.state === 'changed')
  return rows.filter((r) => {
    if (q) return [r.path, r.value, r.default, r.help].some((t) => t?.toLowerCase().includes(q)) // a search looks everywhere
    if (view === 'all') return true
    if (r.lints?.length) return view !== 'absent' || r.state === 'absent'
    if (view === 'judged') return false
    if (view === 'absent') return r.state === 'absent'
    if (view === 'set') return r.state !== 'absent'
    return r.state === 'changed' || !!r.later || (!known && r.state === 'set')
  })
}

function Value({ text, long }) {
  const [open, setOpen] = useState(false)
  if (!text) return <span className="text-muted">not set</span>
  if (!long) return <span className={`${mono} [overflow-wrap:anywhere]`}>{text}</span>
  const lines = text.split('\n')
  const cut = lines.length > 6 && !open
  return (
    <div>
      <pre tabIndex={0} className={`${mono} max-h-80 overflow-auto whitespace-pre rounded bg-surface2/60 p-2 leading-[17px]`}>{(cut ? lines.slice(0, 6) : lines).join('\n')}</pre>
      {lines.length > 6 && <button type="button" aria-expanded={open} className={`${linkCls} text-xs`} onClick={() => setOpen((v) => !v)}>{open ? 'Show less' : `Show all ${lines.length} lines`}</button>}
    </div>
  )
}

export default function ConfigRows({ ctx, one, lints = [], find = '', view: start = 'notable' }) {
  const [view, setView] = useState(start)
  const rows = useMemo(() => rowsShown(one.rows, view, find), [one.rows, view, find])
  const compared = one.rows.some((r) => r.default)
  return (
    <Panel title="What is set" pad={false} sub={one.compared}
      action={<div className="flex flex-wrap items-center gap-3 text-xs"><DocLink href={one.doc}>cr.yaml of {one.release}</DocLink><ObjLink ctx={ctx} obj={one.obj}>Open the resource</ObjLink><Pick label="Show" value={view} options={VIEWS} onChange={setView} /></div>}>
      {rows.length === 0 && <Nothing>{find ? `No setting has “${find}” in it.` : 'Nothing differs from cr.yaml of the release, and nothing is judged.'}</Nothing>}
      {rows.length > 0 && (
        <div className="overflow-x-auto" tabIndex={0} role="group" aria-label="Settings of the custom resource">
          <table className="w-full min-w-[720px]">
            <thead><tr className="border-b"><th scope="col" className={thCls}>Field</th><th scope="col" className={thCls}>Value here</th>{compared && <th scope="col" className={thCls}>In the release</th>}<th scope="col" className={thCls}>State</th><th scope="col" className={thCls}>Line</th></tr></thead>
            {one.groups.map((g) => {
              const l = rows.filter((r) => r.group === g.id)
              if (!l.length) return null
              return (
                <tbody key={g.id}>
                  <tr className="border-b bg-surface2/40"><th scope="colgroup" colSpan={compared ? 5 : 4} className="px-3 py-1.5 text-left text-xs font-semibold">{g.label} <span className="font-normal text-muted">{l.length === g.n ? plural(g.n, 'setting') : `${l.length} of ${g.n}`}</span></th></tr>
                  {l.map((r) => <OneRow key={r.path} ctx={ctx} r={r} compared={compared} lints={lints} />)}
                </tbody>
              )
            })}
          </table>
        </div>
      )}
    </Panel>
  )
}

function OneRow({ ctx, r, compared, lints }) {
  const [tone, word] = STATES[r.state] || STATES.set
  return (
    <tr className="border-b last:border-b-0">
      <th scope="row" className={`${tdCls} max-w-[22rem] text-left font-normal`}>
        <span className={`${mono} [overflow-wrap:anywhere]`}>{r.path}</span>
        {r.help && <span className="mt-0.5 block text-[11px] text-muted">{r.help}</span>}
        {(r.lints || []).map((i) => lints[i] && (
          <span key={i} className="mt-1 block text-xs"><Tone tone={lints[i].severity === 'critical' ? 'bad' : 'warn'}><span className="font-medium">{lints[i].title}</span></Tone> <span className="text-muted">Better: {lints[i].better}</span></span>
        ))}
      </th>
      <td className={`${tdCls} max-w-[26rem]`}><Value text={r.value} long={r.long} />{r.later && <span className="mt-0.5 block text-[11px] text-muted">{r.later}</span>}</td>
      {compared && <td className={`${tdCls} max-w-[16rem]`}>{r.default ? <span className={`${mono} [overflow-wrap:anywhere]`} title={r.from ? `From ${r.from}` : undefined}>{r.default}</span> : <span className="text-muted">nothing known</span>}</td>}
      <td className={`${tdCls} whitespace-nowrap`}><Tone tone={tone}>{r.state === 'same' && r.from === 'the resource definition' ? 'The default' : word}</Tone></td>
      <td className={tdCls}><CiteLink ctx={ctx} cite={r.cite} /></td>
    </tr>
  )
}
