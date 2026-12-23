import { useEffect, useRef, useState } from 'react'
import { Button, ConfirmButton, EmptyState } from '../../components/ui.jsx'
import { Icon } from '../../components/Icons.jsx'
import { Time } from '../../lib/time.js'
import { copyText } from '../../lib/dbxApi.js'
import { KEPT, bytesText, keptOf, keptSays, reportName } from '../../lib/opdDo.js'
import { ReportView } from './ReportMenu.jsx'
import { Busy, Say, Window, saveText, useAlive } from './doParts.jsx'

// KeptPanel: the passes, stops and snapshots that were kept for good, also those of a session that
// is over. It fills the shell's sheet, which it closes once it opened something.
// Props: { ctx, onClose, version, open }. open is the id of one whose report is shown at once. The list is read again when version changes.
export default function KeptPanel({ ctx, onClose, version, open }) {
  const [data, setData] = useState(null)
  const [err, setErr] = useState('')
  const [read, setRead] = useState(null) // { r, text, err }: a report over the list
  const alive = useAlive()
  const src = ctx?.src
  const load = () => ctx.api.kept().then((d) => { if (alive.current) { setData({ src, rows: keptOf(d), says: keptSays(d) }); setErr('') } }).catch((e) => { if (alive.current) setErr(e.message) })
  useEffect(() => { if (src) load() }, [src, version]) // eslint-disable-line react-hooks/exhaustive-deps
  const rows = data && data.src === src ? data.rows : null
  const opened = useRef('')
  useEffect(() => {
    if (!open || !rows || opened.current === open) return
    opened.current = open
    report(rows.find((r) => r.id === open) || { id: open, kind: open.split(':')[0], n: '', title: 'one that is not kept any more' })
  }, [open, rows]) // eslint-disable-line react-hooks/exhaustive-deps
  if (!src) return null
  // The server finds a stop and a snapshot by their id wherever a pass is asked for.
  const report = async (r) => {
    setRead({ r })
    try { const text = await ctx.api.passReport(r.id); if (alive.current) setRead((x) => (x?.r === r ? { r, text } : x)) } catch (e) { if (alive.current) setRead((x) => (x?.r === r ? { r, err: e.message } : x)) }
  }
  const go = (r) => {
    // A stop of a session that is over is not among the ones Step shows: its report has what was kept.
    if (r.kind === 'stop' && !(ctx.state?.stops || []).some((s) => s.n === r.n && s.at === r.at)) { report(r); return }
    onClose?.()
    if (r.kind === 'pass') ctx.openPass?.(r.id)
    else if (r.kind === 'snapshot') ctx.openSnapshot?.(r.x.id || r.id)
    else ctx.openStop?.(r.n)
  }
  const drop = async (r) => {
    try { await ctx.api.forget(r.id); setData((d) => ({ ...d, rows: d.rows.filter((x) => x.id !== r.id) })) } catch (e) { ctx.notify?.(`Not deleted: ${e.message}`, 'danger') }
  }
  return (
    <div className="space-y-3">
      <p className="text-xs text-muted">{`Kept until you delete them, with secrets masked. ${(rows && data.says) || ''}`}</p>
      <KeptList rows={rows} err={err} onOpen={go} onReport={report} onDrop={drop} onRetry={load} />
      {read && (
        <Window wide title={`Report: ${read.r.title}`} sub="Markdown, with secrets masked" onClose={() => setRead(null)}>
          <ReportView text={read.text} err={read.err} onSave={() => saveText(reportName(read.r.kind, read.r.n || '', ctx.target), read.text, 'text/markdown')}
            onCopy={async () => ((await copyText(read.text)) === false ? ctx.notify?.('The browser did not allow copying. Select the Markdown and copy it.', 'warn') : ctx.notify?.('Copied.', 'ok'))} />
        </Window>
      )}
    </div>
  )
}

const ICONS = { pass: Icon.Timeline, stop: Icon.Pause, snapshot: Icon.Snap }

export function KeptList({ rows, err, onOpen, onReport, onDrop, onRetry }) {
  if (err) return <div className="space-y-2"><Say tone="danger">{err}</Say><Button size="sm" variant="outline" onClick={onRetry}>Try again</Button></div>
  if (!rows) return <Busy>Reading what is kept…</Busy>
  if (!rows.length) return <EmptyState icon={<Icon.Package size={18} />} title="Nothing is kept yet" text="Keep on a pass, a stop or a snapshot puts it here. It survives the end of the session and a restart of DBCanvas." />
  return (
    <div className="space-y-3">
      {Object.entries(KEPT).map(([kind, k]) => {
        const mine = rows.filter((r) => r.kind === kind)
        const I = ICONS[kind] || Icon.File
        return mine.length > 0 && (
          <section key={kind} aria-label={k.label}>
            <h3 className="mb-1 text-xs font-semibold text-fg">{`${k.label} (${mine.length})`}</h3>
            <ul className="divide-y rounded-lg border">
              {mine.map((r) => (
                <li key={r.id} className="px-2.5 py-1.5">
                  <div className="flex items-start gap-2">
                    <I size={14} aria-hidden="true" className="mt-0.5 shrink-0 text-muted" />
                    <button type="button" onClick={() => onOpen(r)} aria-label={`Open the ${k.one}: ${r.title}`} className="min-w-0 flex-1 text-left text-xs hover:text-primary">
                      <span className="block break-words font-medium text-fg">{r.title}</span>
                      {r.says && r.says !== r.title && <span className="line-clamp-2 break-words text-muted">{r.says}</span>}
                      <span className="block text-[11px] text-muted"><Time at={r.at} />{[r.by && ` · kept by ${r.by}`, r.bytes > 0 && ` · ${bytesText(r.bytes)}`].filter(Boolean).join('')}</span>
                    </button>
                    <Button size="sm" variant="ghost" onClick={() => onReport(r)} aria-label={`Read the report of the ${k.one}: ${r.title}`} title="Its report, to read, copy or download"><Icon.Text size={13} /></Button>
                    <ConfirmButton size="sm" variant="ghost" confirmLabel="Delete it?" aria-label={`Delete the ${k.one}: ${r.title}`} onConfirm={() => onDrop(r)}><Icon.Trash size={13} /></ConfirmButton>
                  </div>
                </li>
              ))}
            </ul>
          </section>
        )
      })}
    </div>
  )
}
