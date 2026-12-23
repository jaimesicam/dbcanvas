import { useEffect, useMemo, useRef, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { fmtTime, fmtDateTime } from '../../lib/time.js'
import { Bar, cpuText, memText, memoryOf, ofText, pctText, NEAR } from './Bars.jsx'
import FitTable from './FitTable.jsx'

// NodesView.jsx: where things run, what each node has left, and why a pod that waits has nowhere
// to go. Everything here is worked out beside the objects; a dot is the object's own tone.

const MEASURES = [['mem', 'Memory'], ['cpu', 'CPU'], ['vol', 'Volume']]
const SHOWS = [['used', 'In use'], ['asked', 'Asked for']]
const DOT = { bad: 'bg-danger', warn: 'bg-warning', ok: 'bg-success', done: 'bg-muted', gone: 'bg-muted' }
const TONE_WORD = { bad: 'broken', warn: 'changing', ok: 'healthy', done: 'finished', gone: 'deleted' }

const count = (n, one, many = `${one}s`) => `${n} ${n === 1 ? one : many}`
const listed = (names) => (names.length < 2 ? names.join('') : `${names.slice(0, -1).join(', ')} and ${names[names.length - 1]}`)
const textOf = (measure) => (measure === 'cpu' ? cpuText : memText)

function Dot({ tone }) {
  return <span role="img" aria-label={TONE_WORD[tone] || 'no state'} title={TONE_WORD[tone]} className={`inline-block h-2 w-2 shrink-0 rounded-full ${DOT[tone] || 'bg-muted'}`} />
}

function Switch({ label, options, value, onChange }) {
  return (
    <div role="group" aria-label={label} className="flex overflow-hidden rounded-lg border bg-surface">
      {options.map(([id, text]) => (
        <button key={id} type="button" aria-pressed={value === id} onClick={() => onChange(id)}
          className={`px-2.5 py-1 text-xs focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-primary/40 ${value === id ? 'bg-primary/15 font-semibold text-primary' : 'hover:bg-surface2'}`}>
          {text}
        </button>
      ))}
    </div>
  )
}

// nodeBar is a node's bar for one measure: use, what its pods asked for, and what it can give.
export function nodeBar(n, measure, show) {
  const text = textOf(measure)
  const used = n.used ? (measure === 'cpu' ? n.used.cpu : measure === 'mem' ? n.used.mem : n.used.volUsed) || 0 : null
  const asked = (measure === 'vol' ? n.requested?.vol : n.requested?.[measure]) || 0
  if (n.unplaced) return { figure: '', legend: measure === 'vol' ? '' : asked ? `asking for ${text(asked)} in all` : `asking for no ${measure === 'cpu' ? 'CPU' : 'memory'}` }
  const full = measure === 'vol' ? n.used?.volCap || n.allocatable?.vol || 0 : n.allocatable?.[measure] || 0
  const main = show === 'asked' ? asked : used
  return {
    used: show === 'asked' ? null : used, asked, full,
    near: main != null && full > 0 && main / full >= NEAR,
    figure: main == null || !full ? 'not measured' : ofText(main, full, text),
    legend: show === 'asked' ? `asked for: ${full ? pctText(asked / full) : 'nothing'}` : used == null ? `asked for: ${text(asked)}` : `asked for: ${text(asked)}${measure === 'vol' ? ' in volumes' : ''}`,
  }
}

// podBar is a pod's bar: out of its limit, or of the node when it has none.
export function podBar(u, measure, show, node) {
  const text = textOf(measure)
  if (measure === 'vol') {
    if (!u.volCap) return { figure: 'no volume measured', full: 0 }
    return { used: u.volUsed || 0, full: u.volCap, near: u.volUsed / u.volCap >= NEAR, figure: ofText(u.volUsed || 0, u.volCap, text),
      title: u.volShared ? "a directory on the node's disk, so this is how full that disk is" : 'its fullest volume' }
  }
  const asked = (measure === 'cpu' ? u.cpuReq : u.memReq) || 0
  const limit = (measure === 'cpu' ? u.cpuLimit : u.memLimit) || 0
  const room = limit || node?.allocatable?.[measure] || 0
  const of = limit ? 'of its limit' : 'it has no limit, so the bar is out of the node'
  if (show === 'asked' || !node) return { used: null, asked, full: room, figure: asked ? `asks ${text(asked)}` : 'asks for none', title: limit ? `its limit is ${text(limit)}` : 'it has no limit' }
  const m = measure === 'mem' ? memoryOf(u) : null
  if (m?.cont && m.share >= NEAR) return { used: m.used, full: m.full, near: true, figure: ofText(m.used, m.full, text), title: `container ${m.cont} against its own limit` }
  const used = measure === 'cpu' ? u.cpu : u.mem
  if (!used) return { used: null, asked, full: room, figure: asked ? `asks ${text(asked)}` : 'not measured', title: of }
  return { used, asked, full: room, near: limit > 0 && used / limit >= NEAR, figure: limit ? ofText(used, limit, text) : text(used), title: of }
}

function PodRow({ pod, obj, node, measure, show, selected, role, onPick, onHover }) {
  const b = podBar(pod.usage || {}, measure, show, node.unplaced ? null : node)
  const tag = pod.why || role?.text || ''
  return (
    <button type="button" aria-pressed={selected} onClick={() => onPick(pod.uid)} data-node-pod={obj?.name || pod.uid} data-k8s-card={pod.uid} data-tone={obj?.tone}
      onMouseEnter={onHover ? () => onHover(pod.uid) : undefined} onMouseLeave={onHover ? () => onHover(null) : undefined}
      title={`${obj?.namespace ? `${obj.namespace}/` : ''}${obj?.name || pod.uid}: ${obj?.summary || ''}`}
      className={`block w-full rounded-lg border px-2 py-1.5 text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary/40 ${selected ? 'border-primary bg-primary/10 ring-1 ring-primary' : 'bg-surface hover:bg-surface2'} ${node.unplaced && !selected ? 'border-dashed' : ''}`}>
      <span className="flex items-center gap-1.5 text-xs">
        <Dot tone={obj?.tone} />
        <span className="min-w-0 truncate font-semibold">{obj?.name || pod.uid}</span>
        {tag && <span className="ml-auto max-w-[45%] shrink-0 truncate text-[11px] text-muted" title={tag}>{tag}</span>}
      </span>
      <span className="mt-1 flex items-center gap-1.5">
        {b.full > 0 ? <Bar used={b.used} asked={b.asked} full={b.full} near={b.near} label={`${b.figure}${b.title ? `, ${b.title}` : ''}`} /> : <span className="flex-1" />}
        <span className={`shrink-0 whitespace-nowrap text-right font-mono text-[11px] tabular-nums ${b.near ? 'font-semibold text-warning' : 'text-muted'}`} title={b.title}>{b.figure}</span>
      </span>
    </button>
  )
}

function Column({ n, objects, measure, show, sel, roles, match, onPick, onHover }) {
  const [open, setOpen] = useState(false)
  const b = nodeBar(n, measure, show)
  const all = n.pods || []
  const pods = match ? all.filter((p) => match.has(p.uid)) : all
  const folded = match || n.unplaced ? [] : pods.filter((p) => p.system && p.uid !== sel)
  const own = pods.filter((p) => !folded.includes(p))
  const quiet = all.length - pods.length
  const holds = (n.holds || []).map((u) => objects.get(u)).filter(Boolean)
  const cap = n.allocatable || {}
  const size = [(n.roles || []).join(', ') || 'worker', cap.cpu ? cpuText(cap.cpu) : '', cap.mem ? memText(cap.mem) : '',
    cap.pods ? `${all.length} of ${cap.pods} pods` : '', n.version].filter(Boolean).join(' · ')
  const wrong = !n.unplaced && (!n.ready || n.pressure?.length)
  const row = (p) => <PodRow key={p.uid} pod={p} obj={objects.get(p.uid)} node={n} measure={measure} show={show} selected={p.uid === sel} role={roles[p.uid]} onPick={onPick} onHover={onHover} />
  return (
    <section aria-label={n.name} data-node-column={n.name}
      className={`ui-card min-w-0 rounded-xl border bg-surface ${n.unplaced || n.cordoned || !n.ready ? 'border-dashed' : ''}`}>
      <header className="border-b px-3 py-2.5">
        <div className="flex items-center gap-2">
          {n.unplaced
            ? <h3 className="min-w-0 truncate text-sm font-semibold">Not placed</h3>
            : <button type="button" data-k8s-card={n.uid} data-tone={objects?.get?.(n.uid)?.tone} onClick={() => onPick(n.uid)} title={n.name} className="flex min-w-0 items-center gap-2 text-sm font-semibold hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary/40">
                <Dot tone={objects.get(n.uid)?.tone} /><span className="truncate">{n.short || n.name}</span>
              </button>}
          <span className={`ml-auto shrink-0 text-xs font-semibold ${wrong ? 'text-danger' : n.cordoned || n.unplaced ? 'text-warning' : 'text-muted'}`}>{n.state}</span>
        </div>
        <div className="text-[11px] text-muted">
          {n.unplaced ? (n.since ? <span title={fmtDateTime(n.since)}>the first since {fmtTime(n.since)}</span> : 'waiting for a node') : size}
          {n.cordoned && n.since && <span title={fmtDateTime(n.since)}>{` · cordoned since ${fmtTime(n.since)}`}</span>}
          {n.pressure?.length > 0 && <span className="text-danger">{` · ${listed(n.pressure)}`}</span>}
        </div>
        {!n.unplaced && (
          <div className="mt-2 flex items-center gap-2">
            <Bar tall used={b.used} asked={b.asked} full={b.full} near={b.near} label={`${b.figure}, ${b.legend}`} />
            <span className={`shrink-0 font-mono text-[11px] tabular-nums ${b.near ? 'text-warning' : ''}`}>{b.figure}</span>
          </div>
        )}
        {b.legend && <div className="mt-0.5 text-[11px] text-muted">{b.legend}</div>}
      </header>
      <div className="space-y-1.5 p-2">
        {own.map(row)}
        {open && folded.map(row)}
        {folded.length > 0 && (
          <button type="button" aria-expanded={open} onClick={() => setOpen(!open)} className="flex items-center gap-1 px-1 py-0.5 text-[11px] text-muted hover:text-fg">
            <Icon.Chevron size={10} className={open ? 'rotate-180' : ''} />{count(folded.length, 'system pod')}{open ? '' : ', folded'}
          </button>
        )}
        {all.length === 0 && <div className="px-1 text-[11px] text-muted">No pods.</div>}
        {quiet > 0 && <div className="px-1 text-[11px] text-muted">{quiet === 1 ? '1 pod does not match the filter.' : `${quiet} pods do not match the filter.`}</div>}
        {holds.length > 0 && (
          <div className="px-1 text-[11px] text-muted">
            Holds {holds.length === 1 ? 'the volume' : 'the volumes'} of a pod that is not here:{' '}
            {holds.map((o, i) => <span key={o.uid}>{i > 0 && ', '}<button type="button" onClick={() => onPick(o.uid)} className="text-primary hover:underline">{o.name}</button></span>)}
          </div>
        )}
        {n.unplaced && <div className="px-1 text-[11px] text-muted">Select one to see which node fails which test.</div>}
      </div>
    </section>
  )
}

function Panel({ title, sub, children }) {
  return (
    <section className="ui-card min-w-0 rounded-xl border bg-surface" aria-label={title}>
      <header className="border-b px-4 py-3">
        <h3 className="text-sm font-semibold">{title}</h3>
        {sub && <p className="text-xs text-muted">{sub}</p>}
      </header>
      {children}
    </section>
  )
}

export function Risks({ risks, objects, onPick }) {
  return (
    <Panel title="What this layout risks" sub="Read from where things are and what they use. Notes, not alarms.">
      {risks.length === 0 && <p className="px-4 py-3 text-xs text-muted">Nothing stands out: no node carries more than the cluster can lose.</p>}
      <ul className="divide-y">
        {risks.map((r) => {
          const to = (r.uids || []).find((u) => objects.has(u))
          return (
            <li key={`${r.kind}-${r.text}`} className="px-4 py-2.5 text-xs">
              {to ? <button type="button" onClick={() => onPick(to)} className="text-left font-semibold hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary/40">{r.text}</button>
                : <span className="font-semibold">{r.text}</span>}
              {r.detail && <p className="text-muted">{r.detail}</p>}
            </li>
          )
        })}
      </ul>
    </Panel>
  )
}

export function Volumes({ volumes, nodes, onPick }) {
  const short = new Map(nodes.map((n) => [n.name, n.short || n.name]))
  const shared = [...new Set(volumes.filter((v) => v.shared && v.class).map((v) => v.class))]
  return (
    <Panel title="Volumes">
      {volumes.length === 0 ? <p className="px-4 py-3 text-xs text-muted">No claims.</p> : (
        <div className="overflow-x-auto">
          <table className="w-full text-left text-xs">
            <thead><tr className="border-b text-[11px] text-muted">
              <th scope="col" className="px-4 py-1.5 font-normal">Claim</th><th scope="col" className="px-2 py-1.5 font-normal">Node</th>
              <th scope="col" className="px-2 py-1.5 font-normal">Size</th><th scope="col" className="px-4 py-1.5 font-normal">Full</th>
            </tr></thead>
            <tbody>
              {volumes.map((v) => (
                <tr key={v.uid} className="border-b">
                  <th scope="row" className="max-w-[10rem] px-4 py-1.5 font-semibold">
                    <button type="button" onClick={() => onPick(v.uid)} title={`${v.namespace}/${v.name}`} className="block w-full truncate text-left hover:underline">{v.name}</button>
                    <span className="block truncate text-[11px] font-normal text-muted">{[v.namespace, v.class].filter(Boolean).join(' · ')}</span>
                  </th>
                  <td className="max-w-[7rem] truncate px-2 py-1.5 text-muted" title={v.tied ? `It exists on ${v.node} alone.` : v.node}>{short.get(v.node) || v.node || 'none'}</td>
                  <td className="whitespace-nowrap px-2 py-1.5 font-mono text-[11px] tabular-nums">{v.size ? memText(v.size) : ''}</td>
                  <td className="min-w-[6rem] px-4 py-1.5">
                    {v.cap > 0 && (
                      <span className="flex items-center gap-1.5">
                        <Bar used={v.used || 0} full={v.cap} near={(v.used || 0) / v.cap >= NEAR} label={`${ofText(v.used || 0, v.cap, memText)}${v.shared ? " of the node's disk" : ''}`} />
                        <span className={`shrink-0 font-mono text-[11px] tabular-nums ${(v.used || 0) / v.cap >= NEAR ? 'text-warning' : 'text-muted'}`}>{pctText((v.used || 0) / v.cap)}</span>
                      </span>
                    )}
                    {v.note && <span className="text-[11px] text-muted">{v.note}</span>}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {shared.length > 0 && (
        <p className="px-4 py-2.5 text-xs text-muted">
          {`Storage class ${listed(shared)}: a volume is a directory on its node's disk. The bar is how full that disk is, and nothing holds a volume to the size it asked for.`}
        </p>
      )}
    </Panel>
  )
}

// headline says what is wrong with the placement, in one or two sentences.
export function headline(nodes) {
  const waiting = nodes.find((n) => n.unplaced)?.pods?.length || 0
  const name = (n) => n.short || n.name
  const off = nodes.filter((n) => !n.unplaced && n.ready && n.cordoned).map(name)
  const down = nodes.filter((n) => !n.unplaced && !n.ready).map(name)
  const rest = [
    off.length ? `${listed(off)} ${off.length === 1 ? 'is' : 'are'} cordoned and ${off.length === 1 ? 'takes' : 'take'} no new pods.` : '',
    down.length ? `${listed(down)} ${down.length === 1 ? 'is' : 'are'} not ready.` : '',
  ].filter(Boolean).join(' ')
  return { lead: waiting ? `${count(waiting, 'pod')} ${waiting === 1 ? 'has' : 'have'} no node.` : 'Every pod has a node.', rest }
}

// metricsLine says how old and how smooth the figures are, or once why there are none.
export function metricsLine(board, live) {
  const parts = []
  if (board?.metricsAt) parts.push(`Measured at ${fmtTime(board.metricsAt)}. These are averages of about 15 seconds that arrive about as late, so a short peak does not show.`)
  if (board?.metricsNote) parts.push(board.metricsNote)
  if (parts.length === 0) parts.push(live ? 'No use has been measured yet.' : 'No use was measured at this moment, so the bars show what was asked for.')
  return parts.join(' ')
}

export default function NodesView({ ctx }) {
  const { board, select, setHover } = ctx || {}
  const [measure, setMeasure] = useState('mem')
  const [show, setShow] = useState('used')
  const objects = useMemo(() => new Map((board?.objects || []).map((o) => [o.uid, o])), [board?.objects])
  const nodes = board?.nodes || []
  const sel = ctx?.sel?.key || ctx?.sel?.uid || (typeof ctx?.sel === 'string' ? ctx.sel : '')
  // The filter hides pods only while there is one; what the page folds elsewhere is not a filter here.
  const match = useMemo(() => (ctx?.query && ctx?.shown ? new Set(ctx.shown.map((o) => o.uid)) : null), [ctx?.query, ctx?.shown])
  const pick = (uid) => select?.(uid)
  // A pod that waits is picked for its table, which may be below the window.
  const fitRef = useRef(null)
  const unplaced = nodes.some((n) => n.unplaced && (n.pods || []).some((p) => p.uid === sel))
  useEffect(() => {
    if (!unplaced) return undefined
    const t = setTimeout(() => fitRef.current?.scrollIntoView({ block: 'nearest' }), 250)
    return () => clearTimeout(t)
  }, [sel, unplaced])
  if (nodes.length === 0) return <p className="p-4 text-sm text-muted">{board ? 'The nodes of this cluster are not in what was read.' : 'Reading the cluster…'}</p>

  const waiting = nodes.find((n) => n.unplaced)?.pods || []
  const isPod = nodes.some((n) => (n.pods || []).some((p) => p.uid === sel))
  const tryPod = isPod ? sel : waiting[0]?.uid || ''
  const { lead, rest } = headline(nodes)
  const beside = ctx.covered ? { width: `max(420px, calc(100% - ${ctx.covered}px))` } : undefined
  const what = { mem: 'memory', cpu: 'CPU', vol: 'disk' }[measure]
  return (
    <div className="space-y-3" data-k8s-nodes>
      <div className="ui-card sticky left-0 flex flex-wrap items-start gap-3 rounded-xl border bg-surface px-4 py-3" style={beside}>
        <div className="min-w-0 flex-1 basis-80 text-xs text-muted">
          <p className="text-sm text-fg"><span className="font-semibold">{lead}</span>{rest && ` ${rest}`}</p>
          <p className="mt-1">
            {measure === 'vol' ? "A node's bar is how full its disk is, a pod's how full its fullest volume is."
              : show === 'asked' ? `The pale bar is the ${what} asked for. A full bar is what the node can give, or the pod's limit.`
                : `Solid is ${what} in use, pale is what was asked for. A full bar is what the node can give, or the pod's limit.`}{' '}
            {metricsLine(board, ctx.live)}
          </p>
          {nodes.some((n) => n.machine) && <p className="mt-1">The nodes of a K3D cluster share one machine, and each reports all of it: what is free on one is not free again on the next.</p>}
        </div>
        <Switch label="Measure" options={MEASURES} value={measure} onChange={setMeasure} />
        {measure !== 'vol' && <Switch label="Show" options={SHOWS} value={show} onChange={setShow} />}
      </div>

      <div className="grid items-start gap-3" style={{ gridTemplateColumns: 'repeat(auto-fit, minmax(min(100%, 250px), 1fr))' }}>
        {nodes.map((n) => (
          <Column key={n.uid} n={n} objects={objects} measure={measure} show={show} sel={sel} roles={board.roles || {}} match={match} onPick={pick} onHover={setHover} />
        ))}
      </div>

      {/* The drawer covers part of the board: the text and the tables keep to what is left. */}
      <div className="sticky left-0 flex flex-wrap items-start gap-3" style={beside}>
        <div ref={fitRef} className="min-w-0 flex-[999_1_560px]">
          <section className="ui-card min-w-0 rounded-xl border bg-surface" aria-label="Could it run here?">
            {tryPod ? <FitTable ctx={ctx} uid={tryPod} />
              : <p className="px-4 py-3 text-xs text-muted">Select a pod to see on which nodes it could run, and which test stands in the way.</p>}
          </section>
        </div>
        <div className="min-w-0 flex-[1_1_380px] space-y-3">
          <Risks risks={board.risks || []} objects={objects} onPick={pick} />
          <Volumes volumes={board.volumes || []} nodes={nodes} onPick={pick} />
        </div>
      </div>
    </div>
  )
}
