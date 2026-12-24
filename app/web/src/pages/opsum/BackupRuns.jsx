import { Fragment, useMemo, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { RUN_FILTERS, SECRETS, lasted, pickRuns, runAt, runWord, sizeText, stateTone } from '../../lib/opsBackups.js'
import { StateMark } from './BackupStrip.jsx'
import { Cite, Nothing, ObjLink, Panel, Pick, Tone, Trust, linkCls, tdCls, thCls } from './bits.jsx'

// BackupRuns.jsx: every backup with its reason, and the restores.

function Detail({ ctx, r }) {
  const [tone, word] = SECRETS[r.secretState] || SECRETS.unknown
  const say = ctx.fmt.inZone
  const rows = [
    ['Expected', r.due > 0 && ctx.fmt.dateTime(r.due)],
    ['Written to', r.dest],
    ['Its data is from', r.point > 0 && ctx.fmt.dateTime(r.point)],
    ['Can be rolled forward to', r.reach > 0 && ctx.fmt.dateTime(r.reach)],
    ['Size', sizeText(r.size)],
    ['The operator says', r.said],
    ['Storage', r.storageBad && <Tone tone="bad">{r.storageBad}.</Tone>],
    ['Its Secret', r.secret && <span><span className="font-mono text-[11px]">{r.secret}</span> <Tone tone={tone}>{word}</Tone> <span className="text-muted">{say(r.secretWhy)}</span></span>],
    ['Job', r.job && <ObjLink ctx={ctx} obj={r.job} />],
  ].filter(([, v]) => v)
  return (
    <div className="space-y-3 rounded-lg bg-surface2/50 p-3">
      <dl className="grid grid-cols-[max-content_1fr] gap-x-4 gap-y-1 text-xs">{rows.map(([k, v]) => <Fragment key={k}><dt className="text-muted">{k}</dt><dd className="min-w-0 [overflow-wrap:anywhere]">{v}</dd></Fragment>)}</dl>
      {(r.cites || []).map((c, i) => <Cite key={i} ctx={ctx} cite={c} links={i === 0} />)}
      <div className="flex gap-3 text-xs"><Trust trust={r.trust} />{runAt(r) > 0 && <button type="button" className={linkCls} onClick={() => ctx.openTime(runAt(r))}>Show on the timeline</button>}</div>
    </div>
  )
}

const clusterOf = (ctx, id) => ctx.report?.clusters?.find((c) => c.id === id)?.label || id || ''

function Rows({ ctx, runs, open, setOpen, restore, many }) {
  const span = restore ? 6 : 7
  return (
    <div className="overflow-x-auto">
      <table className="w-full min-w-[720px]">
        <thead><tr className="border-b">
          <th className={`${thCls} pl-4`}>State</th><th className={thCls}>{restore ? 'Restore' : 'Backup'}</th><th className={thCls}>When</th><th className={thCls}>Took</th>
          {restore ? <th className={thCls}>From</th> : <><th className={thCls}>Schedule</th><th className={thCls}>Storage</th></>}<th className={thCls}>{restore ? 'What came of it' : 'Reason'}</th>
        </tr></thead>
        <tbody>
          {runs.map((r) => (
            <Fragment key={r.id}>
              <tr id={`run-${r.id}`} className="border-b">
                <td className={`${tdCls} whitespace-nowrap pl-3`}>
                  <button type="button" aria-expanded={open === r.id} aria-label={`${runWord(r)}: ${r.obj.name}. More about it`} onClick={() => setOpen(open === r.id ? '' : r.id)} className="inline-flex items-center gap-1.5 rounded px-1 hover:bg-surface2">
                    <Icon.Chevron size={12} aria-hidden="true" className={`text-muted transition-transform ${open === r.id ? '' : '-rotate-90'}`} /><StateMark state={r.state} /><span className={stateTone(r.state) === 'bad' ? 'font-medium text-danger' : ''}>{runWord(r)}</span>
                  </button>
                </td>
                <td className={`${tdCls} min-w-36`}>{r.state === 'missed' ? <span className="text-muted">none was made</span> : <ObjLink ctx={ctx} obj={r.obj} />}{(r.type || many) && <span className="block text-[11px] text-muted">{[many && clusterOf(ctx, r.cluster), r.type].filter(Boolean).join(' · ')}</span>}</td>
                <td className={`${tdCls} whitespace-nowrap tabular-nums`}>{runAt(r) ? ctx.fmt.dateTime(runAt(r), { seconds: false }) : 'not recorded'}</td>
                <td className={`${tdCls} whitespace-nowrap`}>{lasted(r)}</td>
                {restore ? <td className={`${tdCls} [overflow-wrap:anywhere]`}>{r.from || 'not said'}{r.to && <span className="block text-muted">to {ctx.fmt.inZone(r.to)}</span>}</td>
                  : <><td className={tdCls}>{r.schedule || <span className="text-muted">none</span>}{r.removed && <span className="block text-[11px] text-muted">no longer set</span>}</td><td className={`${tdCls} min-w-32`}>{r.storage}{r.secretState === 'absent' && <div><Tone tone="bad">its Secret does not exist</Tone></div>}{r.storageBad && <div><Tone tone="bad">not defined</Tone></div>}</td></>}
                <td className={`${tdCls} min-w-52 [overflow-wrap:anywhere]`}>{ctx.fmt.inZone(r.reason) || (restore && r.state === 'succeeded' ? 'It finished.' : '')}</td>
              </tr>
              {open === r.id && <tr className="border-b"><td colSpan={span} className="px-4 py-2"><Detail ctx={ctx} r={r} /></td></tr>}
            </Fragment>
          ))}
        </tbody>
      </table>
    </div>
  )
}

const STEP = 25
export function BackupRuns({ ctx, runs, open, setOpen, many }) {
  const [state, setState] = useState('all')
  const [schedule, setSchedule] = useState('')
  const [n, setN] = useState(STEP)
  const names = useMemo(() => [...new Set(runs.map((r) => r.schedule).filter(Boolean))].sort(), [runs])
  const list = pickRuns(runs, { state, schedule })
  // One that was asked for is shown, whatever the choices leave out.
  const at = list.findIndex((r) => r.id === open)
  const asked = open && at < 0 ? runs.filter((r) => r.id === open) : []
  const shown = [...asked, ...list.slice(0, Math.max(n, at + 1))]
  return (
    <Panel title="Backups" sub={runs.some((r) => r.state === 'missed') ? 'Newest first, with those that were due and did not run.' : 'Newest first.'} pad={false} action={runs.length > 0 && (
      <div className="flex flex-wrap gap-3">
        <Pick label="State" value={state} onChange={setState} options={RUN_FILTERS} />
        {names.length > 0 && <Pick label="Schedule" value={schedule} onChange={setSchedule} options={[['', 'All'], ...names.map((x) => [x, x]), ['-', 'None']]} />}
      </div>
    )}>
      {shown.length === 0 ? <Nothing>{runs.length ? 'No backup is like that.' : 'The capture has no backup, and none was due.'}</Nothing> : <Rows ctx={ctx} runs={shown} open={open} setOpen={setOpen} many={many} />}
      {list.length > n && <div className="px-4 py-2 text-xs"><button type="button" className={linkCls} onClick={() => setN(n + 100)}>Show more ({list.length - n} left)</button></div>}
    </Panel>
  )
}

export function Restores({ ctx, runs, open, setOpen, many }) {
  if (!runs.length) return null
  return <Panel title="Restores" sub="What each was made from, and how it ended." pad={false}><Rows ctx={ctx} runs={runs} open={open} setOpen={setOpen} restore many={many} /></Panel>
}
