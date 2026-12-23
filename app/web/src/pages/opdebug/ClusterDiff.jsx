import { useEffect, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { Panel } from '../../components/DebugPanel.jsx'
import { ShowInStates } from '../../components/ShowInStates.jsx'
import { fmtTime } from '../../lib/time.js'
import { addressOf, agoWords, diffCount, objectName, sideOf } from '../../lib/opdValues.js'
import { selectCls } from '../k8s/bits.jsx'
import { iconBtn } from './ValueRow.jsx'

// ClusterDiff: the copy of an object the operator holds against the object in the API server now.
// Props: { ctx, frame, live, value, objects, onPick, onClose, bare }. The commonest surprise in an
// operator is a copy that is older than it looks. `bare` draws it inside another panel.

export default function ClusterDiff({ ctx = {}, frame, live = true, value, objects = [], onPick, onClose, bare }) {
  const v = value || objects[0] || null
  const [got, setGot] = useState(null)
  const [turn, setTurn] = useState(0)
  const id = v ? `${v.ref || ''}|${v.expr || ''}|${frame}|${ctx.state?.stop?.n || 0}` : ''
  useEffect(() => {
    if (!v || !live) return undefined
    let on = true
    setGot(null)
    ctx.call('cluster', addressOf(v, frame)).then((r) => { if (on) setGot({ r }) }).catch((e) => { if (on) setGot({ err: e.message }) })
    return () => { on = false }
  }, [id, live, turn]) // eslint-disable-line react-hooks/exhaustive-deps
  if (!v) return null
  const o = v.object
  const options = objects.some((x) => x.expr === v.expr) ? objects : [v, ...objects]
  const body = (
    <>
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1 px-3 pt-2 text-[11px] text-muted">
        {options.length > 1 && onPick ? (
          <select aria-label="Which object to compare" className={`${selectCls} min-w-0 max-w-full`} value={options.findIndex((x) => x.expr === v.expr)} onChange={(e) => onPick(options[Number(e.target.value)])}>
            {options.map((x, i) => <option key={`${x.expr}${i}`} value={i}>{`${x.expr}: ${objectName(x.object)}`}</option>)}
          </select>
        ) : <span><span className="font-mono text-fg">{v.expr || v.name}</span>{o && `, ${objectName(o)}`}</span>}
        {o && ctx.src && <ShowInStates src={ctx.src} kind={o.kind} ns={o.ns} name={o.name} />}
        <button type="button" disabled={!live} onClick={() => setTurn(turn + 1)} className="ml-auto text-primary hover:underline disabled:opacity-50">Ask again</button>
      </div>
      {!got ? <p role="status" className="px-3 py-2 text-xs text-muted">{live ? 'Asking the API server…' : 'It can be compared while the operator is stopped here.'}</p>
        : got.err ? <p role="alert" className="px-3 py-2 text-xs text-danger">{got.err}</p>
          : <DiffResult r={got.r} />}
    </>
  )
  if (!bare) return <Panel id="clusterdiff" title="In memory against the cluster" className="max-h-80 shrink-0" bodyClass="overflow-auto" action={onClose && <button type="button" aria-label="Close the comparison" onClick={onClose} className={iconBtn}><Icon.Close size={14} /></button>}>{body}</Panel>
  return (
    <section aria-label="In memory against the cluster" className="max-h-[45%] shrink-0 overflow-auto border-t">
      <div className="flex items-center justify-between px-3 pt-2"><h4 className="text-xs font-semibold text-fg">In memory against the cluster</h4>{onClose && <button type="button" aria-label="Close the comparison" onClick={onClose} className={iconBtn}><Icon.Close size={14} /></button>}</div>
      {body}
    </section>
  )
}

// r is the server's answer: { diff, says, inMemory, live, at }, the two objects as YAML.
export function DiffResult({ r = {} }) {
  const at = r.at || Date.now()
  const n = diffCount(r.diff)
  const mem = sideOf(r.inMemory, at)
  const now = sideOf(r.live, at)
  return (
    <div className="px-3 pb-2 pt-1">
      <p className="flex items-start gap-1.5 text-xs text-fg" data-says>
        {n.same ? <Icon.StatusOk size={14} className="mt-px shrink-0 text-success" /> : <Icon.StatusWarn size={14} className="mt-px shrink-0 text-warning" />}
        <span>{r.says || (n.same ? 'The operator holds what is in the cluster now.' : 'The operator holds an older copy than what is in the cluster now.')}</span>
      </p>
      <dl className="mt-1 grid grid-cols-[auto_1fr] gap-x-3 text-[11px] text-muted">
        <dt><span className="font-mono text-danger">− </span>In memory</dt>
        <dd>{sideText(mem, 'as the operator holds it')}</dd>
        <dt><span className="font-mono text-success">+ </span>In the cluster</dt>
        <dd>{r.live ? `${sideText(now, '')}${sideText(now, '') && ', '}read at ${fmtTime(at)}` : 'it is not there'}</dd>
      </dl>
      {!n.same && <DiffLines diff={r.diff} />}
    </div>
  )
}
const sideText = (side, other) => [side.ms >= 0 ? `last changed ${agoWords(side.ms)} ago` : other, side.rv && `version ${side.rv}`].filter(Boolean).join(', ')

const OPS = { '-': { cls: 'bg-danger/10', say: 'in memory: ' }, '+': { cls: 'bg-success/10', say: 'in the cluster: ' }, '@': { cls: 'text-muted', say: '' }, ' ': { cls: 'text-muted', say: '' } }

export function DiffLines({ diff }) {
  return (
    <div className="mt-1.5 overflow-x-auto rounded-lg border py-1 font-mono text-[11px] leading-[18px]">
      {(diff || []).map((l, i) => {
        const o = OPS[l.op] || OPS[' ']
        return (
          <div key={i} data-op={l.op} className={`flex px-2 ${o.cls}`}>
            <span aria-hidden="true" className="w-4 shrink-0">{l.op === '-' ? '−' : l.op === '+' ? '+' : ''}</span>{o.say && <span className="sr-only">{o.say}</span>}
            <span className="whitespace-pre">{l.op === '@' ? l.text || '…' : l.text}</span>
          </div>
        )
      })}
    </div>
  )
}
