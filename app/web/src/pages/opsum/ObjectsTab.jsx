import { memo, useMemo, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { inputCls } from '../../components/ui.jsx'
import { ageText, count, filterRows, groupRows, kindsOf, n0, refText, sortRows } from '../../lib/opsFind.js'
import { LinkText, Loaded, Nothing, ObjLink, Panel, Pick, Severity, Tone, linkCls, tdCls, thCls } from './bits.jsx'
import useTab from './useTab.js'

// ObjectsTab: every object of the capture in one table, grouped by kind, namespace, node or image. Healthy
// rows are folded into one line per group. A row opens the object beside the page.

const GROUPS = [['kind', 'kind'], ['image', 'image'], ['node', 'node'], ['ns', 'namespace'], ['', 'nothing']]
const COLS = [['kind', 'Kind'], ['name', 'Name'], ['state', 'State'], ['node', 'Node'], ['age', 'Age'], ['problem', 'Problem and details']]
const STEP = 200 // rows of a group drawn at once

const Row = memo(function Row({ ctx, r, at, by, manyNs }) {
  const open = () => ctx.openObject(r.obj)
  return (
    <tr className="cursor-pointer border-b last:border-b-0 hover:bg-surface2/50" onClick={(e) => { if (!e.target.closest('button, a') && !String(getSelection() || '')) open() }}>
      {by !== 'kind' && <td className={`${tdCls} text-muted`}>{r.obj.kind}</td>}
      <td className={`${tdCls} min-w-44`}><ObjLink ctx={ctx} obj={r.obj} />{manyNs && r.obj.ns && by !== 'ns' && <span className="block text-[11px] text-muted">{r.obj.ns}</span>}</td>
      <td className={`${tdCls} whitespace-nowrap`}>{r.state && r.state !== '—' ? <Tone tone={r.tone}>{r.state}</Tone> : <span className="sr-only">It has no state of its own</span>}</td>
      {by !== 'node' && <td className={`${tdCls} text-muted [overflow-wrap:anywhere]`}>{r.node}</td>}
      <td className={`${tdCls} whitespace-nowrap tabular-nums text-muted`} title={!r.created ? 'Its creation is not in the capture' : r.least ? `First recorded ${ctx.fmt.dateTime(r.created)}. Its creation is not in the capture` : `Created ${ctx.fmt.dateTime(r.created)}`}>{ageText(r.created, at, r.least) || <span className="sr-only">not in the capture</span>}</td>
      <td className={`${tdCls} w-[38%]`}>
        {r.problem && <span className="block">{r.severity && <><Severity severity={r.severity} />{' '}</>}{r.problemId ? <LinkText className={linkCls} onClick={() => ctx.openProblem(r.problemId)}>{ctx.fmt.inZone(r.problem)}</LinkText> : ctx.fmt.inZone(r.problem)}{r.aside && <span className="text-muted"> (marked as expected)</span>}</span>}
        {r.note && <span className="block text-muted">{r.note}</span>}
      </td>
    </tr>
  )
})

const FoldButton = ({ shown, set, n, names, className = '' }) => (
  <button type="button" aria-expanded={shown} className={`inline-flex items-center gap-1.5 text-left text-muted hover:text-fg ${className}`} onClick={() => set((s) => !s)}>
    <Icon.Chevron size={12} aria-hidden="true" className={shown ? '' : '-rotate-90'} />{shown ? 'Fold the healthy ones' : <span>{n0(n)} with nothing wrong: {names}{n > 3 ? ` and ${n0(n - 3)} more` : ''}</span>}
  </button>
)

function Group({ ctx, g, at, by, manyNs, open, cols }) {
  const [shown, setShown] = useState(false)
  const [upTo, setUpTo] = useState(STEP)
  const all = open || shown
  const rows = all ? [...g.rows, ...g.folded] : g.rows
  const calm = !!by && !g.rows.length && !open // the group's own line is its fold
  const names = g.folded.slice(0, 3).map((r) => r.obj.name).join(', ')
  return (
    <tbody>
      {by && <tr className="border-b bg-surface2/50"><th scope="colgroup" colSpan={cols} className="px-3 py-1.5 text-left text-xs font-semibold">{by === 'node' && g.id ? <ObjLink ctx={ctx} obj={{ kind: 'Node', name: g.id }} /> : g.label} {calm ? <FoldButton shown={shown} set={setShown} n={g.folded.length} names={names} className="ml-1 font-normal" /> : <span className="font-normal text-muted">{g.rows.length ? `${n0(g.rows.length)} of ${n0(g.rows.length + g.folded.length)} to look at` : `${n0(g.folded.length)}, nothing wrong`}</span>}</th></tr>}
      {rows.slice(0, upTo).map((r) => <Row key={`${refText(r.obj)}|${r.obj.uid || ''}`} ctx={ctx} r={r} at={at} by={by} manyNs={manyNs} />)}
      {rows.length > upTo && <tr className="border-b"><td colSpan={cols} className={tdCls}><button type="button" className={linkCls} onClick={() => setUpTo((n) => n + 5 * STEP)}>Show {n0(Math.min(5 * STEP, rows.length - upTo))} more of {n0(rows.length)}</button></td></tr>}
      {!open && !calm && g.folded.length > 0 && <tr className="border-b last:border-b-0"><td colSpan={cols} className={tdCls}><FoldButton shown={shown} set={setShown} n={g.folded.length} names={names} /></td></tr>}
    </tbody>
  )
}

function Images({ ctx, images, q }) {
  const [open, setOpen] = useState(() => new Set())
  const words = q.toLowerCase().split(/\s+/).filter(Boolean)
  const list = images.map((i) => ({ ...i, pods: i.pods.filter((p) => ctx.matches(p)) }))
    .filter((i) => i.pods.length && words.every((w) => `${i.image} ${i.note || ''} ${i.pods.map((p) => `${p.name} ${p.container}`).join(' ')}`.toLowerCase().includes(w)))
  if (!list.length) return <Nothing>No image matches.</Nothing>
  return (
    <table className="w-full">
      <thead><tr className="border-b">{['Image', 'Version', 'State', 'Runs in'].map((h) => <th key={h} scope="col" className={thCls}>{h}</th>)}</tr></thead>
      <tbody>{list.map((i) => {
        const pods = new Set(i.pods.map((p) => `${p.ns}/${p.name}`)).size
        const on = open.has(i.image)
        return (
          <tr key={i.image} className="border-b last:border-b-0">
            <td className={`${tdCls} [overflow-wrap:anywhere]`}>{i.repo}</td>
            <td className={`${tdCls} whitespace-nowrap font-mono text-[11px]`}>{i.tag || 'none given'}</td>
            <td className={tdCls}><Tone tone={i.tone}>{i.note || 'In use'}</Tone></td>
            <td className={`${tdCls} w-[42%]`}>
              <button type="button" aria-expanded={on} className={linkCls} onClick={() => setOpen((s) => { const n = new Set(s); if (!n.delete(i.image)) n.add(i.image); return n })}>{count(pods, 'pod')}, {count(i.pods.length, 'container')}</button>
              {on && <ul className="mt-1 space-y-0.5">{i.pods.map((p, k) => <li key={k}><ObjLink ctx={ctx} obj={p} /></li>)}</ul>}
            </td>
          </tr>
        )
      })}</tbody>
    </table>
  )
}

export function ObjectsView({ ctx, data, start = {} }) {
  const [q, setQ] = useState(start.q || '')
  const [by, setBy] = useState(start.by ?? 'kind')
  const [kind, setKind] = useState(start.kind || '')
  const [all, setAll] = useState(!!start.all)
  const [system, setSystem] = useState(!!start.system)
  const [sort, setSort] = useState(start.sort || { by: '', down: false })
  const { rows, images, at } = data
  const kinds = useMemo(() => kindsOf(rows.filter((r) => system || !r.system || !r.fold)), [rows, system])
  const shown = useMemo(() => filterRows(rows, { q, kind, system, matches: ctx.matches }), [rows, q, kind, system, ctx.matches])
  const groups = useMemo(() => groupRows(sortRows(shown, sort.by, sort.down), by), [shown, sort, by])
  // Groups with something to look at come first; what has nothing wrong is one line each below.
  const order = useMemo(() => (sort.by ? groups : [...groups.filter((g) => g.rows.length), ...groups.filter((g) => !g.rows.length)]), [groups, sort.by])
  const look = shown.filter((r) => !r.fold).length
  const manyNs = new Set(shown.map((r) => r.obj.ns).filter(Boolean)).size > 1
  const cols = COLS.filter(([id]) => id !== by)
  const hidden = rows.filter((r) => r.system && r.fold).length
  const click = (id) => setSort((s) => (s.by !== id ? { by: id, down: false } : s.down ? { by: '', down: false } : { by: id, down: true }))
  return (
    <Panel pad={false} title="Objects" sub={by === 'image' ? `${count(images.length, 'image')} in use. Two versions of one image in one cluster are often an upgrade that has not finished.` : `${count(shown.length, 'object')}, ${look ? `${n0(look)} to look at` : 'nothing wrong with any of them'}. Ages are counted to the capture${rows.some((r) => !r.created) ? ', where it keeps a time' : ''}.`}>
      <div className="flex flex-wrap items-center gap-x-3 gap-y-2 border-b px-4 py-2.5">
        <span className="relative"><Icon.Search size={13} aria-hidden="true" className="pointer-events-none absolute left-2 top-1/2 -translate-y-1/2 text-muted" />
          <input type="search" value={q} onChange={(e) => setQ(e.target.value)} onKeyDown={(e) => { if (e.key === 'Escape') { e.stopPropagation(); if (q) setQ(''); else e.currentTarget.blur() } }} aria-label="Filter the objects" placeholder="Filter: name, state, node, image" className={`${inputCls} w-60 py-1 pl-7 text-xs`} /></span>
        <Pick label="Grouped by" value={by} options={GROUPS} onChange={setBy} />
        {by !== 'image' && <>
          <Pick label="Kind" value={kind} options={[['', 'every kind'], ...kinds.map(([k, n]) => [k, `${k} (${n0(n)})`])]} onChange={setKind} />
          <label className="inline-flex items-center gap-1.5 text-xs"><input type="checkbox" checked={all} onChange={(e) => setAll(e.target.checked)} />Show the healthy ones</label>
          {hidden > 0 && <label className="inline-flex items-center gap-1.5 text-xs" title="Objects of kube-system and other parts of Kubernetes. One in trouble is always shown."><input type="checkbox" checked={system} onChange={(e) => setSystem(e.target.checked)} />Kubernetes&rsquo; own ({n0(hidden)})</label>}
        </>}
      </div>
      <div className="overflow-x-auto">
        {by === 'image' ? <Images ctx={ctx} images={images} q={q} /> : !shown.length ? <Nothing>No object matches what is asked for.</Nothing> : (
          <table className="w-full min-w-[760px]">
            <thead><tr className="border-b">{cols.map(([id, label]) => (
              <th key={id} scope="col" aria-sort={sort.by === id ? (sort.down ? 'descending' : 'ascending') : 'none'} className={thCls}>
                <button type="button" className="inline-flex items-center gap-1 hover:text-fg" onClick={() => click(id)}>{label}<Icon.Chevron size={11} aria-hidden="true" className={sort.by === id ? (sort.down ? '' : 'rotate-180') : 'invisible'} /></button>
              </th>
            ))}</tr></thead>
            {order.map((g) => <Group key={`${by}|${g.id}`} ctx={ctx} g={g} at={at} by={by} manyNs={manyNs} open={all || !!q.trim() || !!kind} cols={cols.length} />)}
          </table>
        )}
      </div>
    </Panel>
  )
}

export default function ObjectsTab({ ctx }) {
  const tab = useTab(ctx, 'objects')
  return <Loaded tab={tab} what="the objects">{(data) => <ObjectsView ctx={ctx} data={data} />}</Loaded>
}
