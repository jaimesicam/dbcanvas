import { useEffect, useRef, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { Badge, Button, pageTab, pageTabs } from '../../components/ui.jsx'
import { TABS } from '../../lib/opsLink.js'
import { bytes, captureName, clusterText, plural } from '../../lib/opsShell.js'
import { opSummaryApi } from '../../lib/opSummaryApi.js'
import { timeZoneMode } from '../../lib/time.js'
import { Menu, MenuRule, menuItem } from '../k8s/Menu.jsx'
import { Tone } from './bits.jsx'
import { Search, TakeAway } from './parts.jsx'

// The head of the page: which capture, of when, by which collector, how much of it there is, which of
// its clusters, and what can be done with it. Then the row of tabs.

export const zoneWord = (at = Date.now()) => {
  if (timeZoneMode() === 'utc') return 'UTC'
  const m = -new Date(at).getTimezoneOffset()
  const two = (n) => String(Math.floor(n)).padStart(2, '0')
  return `your time, UTC${m < 0 ? '−' : '+'}${two(Math.abs(m) / 60)}:${two(Math.abs(m) % 60)}`
}

// useMenu opens a menu under a button: [rect or null, the button's onClick, close].
function useMenu() {
  const [at, setAt] = useState(null)
  return [at, (e) => { const r = e.currentTarget.getBoundingClientRect(); setAt({ x: r.left, y: r.bottom + 4 }) }, () => setAt(null)]
}

export function CaptureMenu({ ctx, dumps, onDone }) {
  const { report } = ctx
  const mine = report.dump
  const same = (d) => (d.cluster === mine?.cluster ? 0 : 1)
  const list = (dumps || []).filter((d) => d.id !== ctx.dump).sort((a, b) => same(a) - same(b) || Date.parse(b.capturedAt) - Date.parse(a.capturedAt)).slice(0, 8)
  const pick = (fn) => () => { onDone(); fn() }
  return (
    <>
      <button type="button" role="menuitem" className={menuItem} onClick={pick(ctx.openCaptures)}><Icon.Package size={14} className="shrink-0" />All captures, upload, capture now</button>
      {mine && <a role="menuitem" className={menuItem} href={opSummaryApi.downloadURL(mine.id)} download onClick={onDone}><Icon.File size={14} className="shrink-0" />Download the archive{mine.sizeBytes > 0 ? ` (${bytes(mine.sizeBytes)})` : ''}</a>}
      <button type="button" role="menuitem" className={menuItem} onClick={pick(() => ctx.openLogs())}><Icon.Logs size={14} className="shrink-0" />Its logs in Log Summary</button>
      <a role="menuitem" className={menuItem} href={`#diagnose/k8s?c=${encodeURIComponent(ctx.src)}`} onClick={onDone}><Icon.K8sStates size={14} className="shrink-0" />Its objects in Kubernetes States</a>
      {dumps === null && <div role="status" className="px-2.5 py-1 text-[11px] text-muted">Loading the other captures…</div>}
      {list.length > 0 && <><MenuRule /><div className="px-2.5 pb-0.5 pt-1 text-[11px] text-muted">Open another capture</div></>}
      {list.map((d) => (
        <button key={d.id} type="button" role="menuitem" className={menuItem} onClick={pick(() => ctx.openCapture(d.id))}>
          <span className="min-w-0 flex-1 truncate">{d.note || d.cluster || d.fileName}</span><span className="shrink-0 text-muted">{ctx.fmt.short(d.capturedAt)}</span>
        </button>
      ))}
    </>
  )
}

const STATE = { ready: 'good', running: 'good', active: 'good', error: 'bad', failed: 'bad' }
export function ClusterRows({ ctx, onDone }) {
  const l = ctx.report.clusters
  const row = (id, label, more) => (
    <button key={id} type="button" role="menuitem" aria-current={ctx.cluster === id ? 'true' : undefined} className={menuItem} onClick={() => { onDone(); ctx.setCluster(id) }}>
      <span className="w-3.5 shrink-0">{ctx.cluster === id && <Icon.Check size={13} aria-hidden="true" />}</span><span className="min-w-0 flex-1 truncate">{label}</span>{more}
    </button>
  )
  return (
    <>
      {l.map((c) => row(c.id, c.label, c.state ? <Tone tone={STATE[c.state.toLowerCase()] || 'warn'} className="shrink-0">{c.state}</Tone> : <span className="shrink-0 text-muted">no state</span>))}
      <MenuRule />
      {row('all', `All ${l.length} clusters together`)}
    </>
  )
}

export default function Header({ ctx, busy }) {
  const { report, problem } = ctx
  const [capAt, openCap, closeCap] = useMenu()
  const [cluAt, openClu, closeClu] = useMenu()
  const [dumps, setDumps] = useState(null)
  useEffect(() => { if (capAt) opSummaryApi.dumps().then(setDumps).catch(() => setDumps([])) }, [capAt])
  const cov = report.coverage || {}
  const d = report.dump
  return (
    <header className="space-y-2">
      <div className="flex flex-wrap items-center gap-2">
        <div className="min-w-0 flex-[1_1_220px]">
          <h1 className="text-xl font-semibold leading-tight">Operator Summary</h1>
        </div>
        <Button variant="outline" aria-haspopup="menu" aria-expanded={!!capAt} onClick={openCap} title="Which capture: its files, its logs, and the others that are kept">
          <Icon.Package size={14} /><span className="max-w-72 truncate">{captureName(report)}</span><Icon.Chevron size={13} />
        </Button>
        {report.clusters.length > 1 && (
          <Button variant="outline" aria-haspopup="menu" aria-expanded={!!cluAt} onClick={openClu} title="The page is about the picked cluster"><span className="max-w-72 truncate">{clusterText(report)}</span><Icon.Chevron size={13} /></Button>
        )}
        <Button variant="outline" onClick={() => ctx.openCompare()} title="Which problems are new, still there or gone, and what changed">Compare with…</Button>
        <TakeAway ctx={ctx} problem={problem} wait={null} />
        <Button onClick={() => ctx.openCopy(problem)} title="A stack with the same operator, versions and custom resource, to try it here">Deploy a copy</Button>
      </div>
      <p className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-muted">
        {report.capturedAt > 0 && <span title={ctx.fmt.hover(report.capturedAt)}>Captured <b className="font-medium text-fg">{ctx.fmt.dateTime(report.capturedAt)}</b> ({zoneWord(report.capturedAt)})</span>}
        {report.clusters.length === 1 && <span>· {report.clusters[0].label}</span>}
        {cov.collector && <span>· {cov.collector}</span>}
        {(cov.line || cov.files > 0) && <span>· {cov.line || `${plural(cov.read || cov.files, 'file')} read`}</span>}
        {d?.uploadedAt ? <Badge>uploaded</Badge> : d?.stackName ? <span>· from stack {d.stackName}</span> : null}
        {(cov.notes?.length > 0 || cov.sampled?.length > 0) && <CoverageNotes cov={cov} />}
        {busy && <span role="status" className="text-primary">Reading…</span>}
      </p>
      {capAt && <Menu x={capAt.x} y={capAt.y} label="Capture" onClose={closeCap}><CaptureMenu ctx={ctx} dumps={dumps} onDone={closeCap} /></Menu>}
      {cluAt && <Menu x={cluAt.x} y={cluAt.y} label="Cluster" onClose={closeClu}><ClusterRows ctx={ctx} onDone={closeClu} /></Menu>}
    </header>
  )
}

function CoverageNotes({ cov }) {
  const [open, setOpen] = useState(false)
  return (
    <>
      <button type="button" aria-expanded={open} className="font-medium text-primary hover:underline" onClick={() => setOpen((v) => !v)}>{open ? 'Hide the details' : cov.sampled?.length ? 'What was not read whole' : 'More about the capture'}</button>
      {open && (
        <span className="block w-full space-y-0.5 rounded-lg border bg-surface px-3 py-2">
          {(cov.notes || []).map((n) => <span key={n} className="block">{n}</span>)}
          {cov.sampled?.length > 0 && <span className="block">Too long to read whole, so only the beginning and the end were read: <span className="font-mono text-[11px]">{cov.sampled.join(', ')}</span></span>}
        </span>
      )}
    </>
  )
}

const BADGE = { overview: (r) => r.problems.filter((p) => !p.aside).length, config: (r) => r.counts?.lint || 0 }
const SAYS = { overview: 'problems', config: 'settings to look at' }

export function TabRow({ ctx }) {
  const ref = useRef(null)
  const key = (e) => {
    const by = { ArrowRight: 1, ArrowLeft: -1 }[e.key]
    if (!by) return
    e.preventDefault()
    const i = TABS.findIndex(([id]) => id === ctx.tab)
    const [id] = TABS[(i + by + TABS.length) % TABS.length]
    ctx.setTab(id)
    ref.current?.querySelector(`#ops-tab-${id}`)?.focus()
  }
  return (
    <div className="flex flex-wrap items-end gap-x-3 gap-y-2">
      <div ref={ref} role="tablist" aria-label="Operator Summary" onKeyDown={key} className={`relative ${pageTabs} min-w-0 flex-[1_1_560px]`}>
        {TABS.map(([id, label]) => {
          const n = BADGE[id]?.(ctx.report) || 0
          return (
            <button key={id} id={`ops-tab-${id}`} type="button" role="tab" aria-selected={ctx.tab === id} aria-controls={`ops-panel-${id}`} tabIndex={ctx.tab === id ? 0 : -1} className={pageTab(ctx.tab === id)} onClick={() => ctx.setTab(id)}>
              {label}{n > 0 && <span title={`${n} ${SAYS[id]}`} className="rounded-full bg-surface2 px-1.5 text-[11px] font-medium text-muted">{n}<span className="sr-only"> {SAYS[id]}</span></span>}
            </button>
          )
        })}
      </div>
      <div className="relative ml-auto"><Search ctx={ctx} wait={null} /></div>
    </div>
  )
}
