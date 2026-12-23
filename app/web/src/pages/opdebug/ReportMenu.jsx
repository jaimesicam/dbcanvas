import { useEffect, useState } from 'react'
import { Button } from '../../components/ui.jsx'
import { Icon } from '../../components/Icons.jsx'
import { casesApi } from '../../lib/casesApi.js'
import { copyText } from '../../lib/dbxApi.js'
import { Markdown } from '../../lib/scratch/markdown.jsx'
import { mdParts, reportName } from '../../lib/opdDo.js'
import { Menu, MenuRule, menuItem } from '../k8s/Menu.jsx'
import { Busy, Say, Window, saveText, useAlive } from './doParts.jsx'

// ReportMenu: a report of the session, a pass or a stop as Markdown: read it, copy it, download it,
// or put it into an investigation. The server writes it, with secrets masked.
//   Props: { ctx, pass, stop, snapshot, label, size }. pass is an opdPass, stop an opdStop, snapshot an
//   opdSnapshot; the session is always offered.
export default function ReportMenu({ ctx, pass, stop, snapshot, label = 'Report', size = 'sm' }) {
  const [at, setAt] = useState(null)
  const [view, setView] = useState(null) // { kind, id, title, text, err }
  const [asking, setAsking] = useState(null)
  const alive = useAlive()
  if (!ctx?.src) return null
  const subjects = subjectsOf({ pass, stop, snapshot })
  const read = (s) => ({ pass: () => ctx.api.passReport(s.id), stop: () => ctx.api.stopReport(s.id), snapshot: () => ctx.api.passReport(`snapshot:${String(s.id).replace(/^snapshot:/, '')}`), session: () => ctx.api.sessionReport() })[s.kind]()
  const name = (s) => reportName(s.kind, s.id, ctx.target)
  const act = {
    view: async (s) => {
      setAt(null); setView({ s })
      try { const text = await read(s); if (alive.current) setView({ s, text }) } catch (e) { if (alive.current) setView({ s, err: e.message }) }
    },
    copy: async (s) => {
      setAt(null)
      try {
        const text = await read(s)
        if ((await copyText(text)) === false) { setView({ s, text }); ctx.notify?.('The browser did not allow copying. The report is open: copy it from there.', 'warn') } else ctx.notify?.('The report is copied as Markdown.', 'ok')
      } catch (e) { ctx.notify?.(`No report: ${e.message}`, 'danger') }
    },
    save: async (s) => { setAt(null); try { saveText(name(s), await read(s), 'text/markdown') } catch (e) { ctx.notify?.(`No report: ${e.message}`, 'danger') } },
    add: async (s, caseId) => {
      setAsking(null); setAt(null)
      try {
        const to = caseId || (await casesApi.create(`${ctx.target?.cluster || 'Operator'}: ${s.title}`)).id
        if (s.kind === 'session') await casesApi.add(to, { files: [new File([await read(s)], name(s), { type: 'text/markdown' })] })
        else await ctx.api.toCase({ ...(s.kind === 'pass' ? { ids: [s.id] } : { [s.kind]: s.id }), caseId: to })
        ctx.notify?.(`${s.title[0].toUpperCase()}${s.title.slice(1)} is in the investigation. It is under Investigations.`, 'ok')
      } catch (e) { ctx.notify?.(`Not added: ${e.message}`, 'danger') }
    },
  }
  return (
    <>
      <Button size={size} variant="outline" aria-haspopup="menu" aria-expanded={!!at} title="A Markdown report, with secrets masked" onClick={(e) => { const r = e.currentTarget.getBoundingClientRect(); setAsking(null); setAt({ x: r.left, y: r.bottom + 4 }) }}>
        <Icon.Text size={14} />{label}<Icon.Chevron size={13} />
      </Button>
      {at && (
        <Menu key={asking ? 'cases' : 'top'} x={at.x} y={at.y} label={label} onClose={() => { setAt(null); setAsking(null) }}>
          {asking ? <CaseList subject={asking} onPick={(id) => act.add(asking, id)} /> : <ReportItems subjects={subjects} act={act} onAdd={setAsking} />}
        </Menu>
      )}
      {view && (
        <Window wide title={`Report: ${view.s.title}`} sub="Markdown, with secrets masked" onClose={() => setView(null)}>
          <ReportView text={view.text} err={view.err} onCopy={async () => { if ((await copyText(view.text)) === false) ctx.notify?.('The browser did not allow copying. Select the Markdown and copy it.', 'warn'); else ctx.notify?.('Copied.', 'ok') }} onSave={() => saveText(name(view.s), view.text, 'text/markdown')} />
        </Window>
      )}
    </>
  )
}

export const subjectsOf = ({ pass, stop, snapshot }) => [
  pass && { kind: 'pass', id: pass.id, title: 'this pass' }, stop && { kind: 'stop', id: stop.n, title: 'this stop' },
  snapshot && { kind: 'snapshot', id: snapshot.id, title: 'this snapshot' }, { kind: 'session', id: '', title: 'the session so far' },
].filter(Boolean)

export function ReportItems({ subjects, act, onAdd }) {
  return subjects.map((s, i) => (
    <div key={s.kind} role="group" aria-label={s.title}>
      {i > 0 && <MenuRule />}
      <div className="px-2.5 pb-0.5 pt-1 text-[11px] text-muted">{`Of ${s.title}`}</div>
      <button type="button" role="menuitem" className={menuItem} onClick={() => act.view(s)}><Icon.Eye size={14} />Read it</button>
      <button type="button" role="menuitem" className={menuItem} onClick={() => act.copy(s)}><Icon.Copy size={14} />Copy as Markdown</button>
      <button type="button" role="menuitem" className={menuItem} onClick={() => act.save(s)}><Icon.File size={14} />Download</button>
      <button type="button" role="menuitem" className={menuItem} onClick={() => onAdd(s)}><Icon.Flask size={14} />Add to an investigation…</button>
    </div>
  ))
}

function CaseList({ subject, onPick }) {
  const [cases, setCases] = useState(null)
  const [busy, setBusy] = useState(false)
  useEffect(() => { let on = true; casesApi.list().then((r) => on && setCases(r?.cases || [])).catch(() => on && setCases([])); return () => { on = false } }, [])
  const pick = (id) => { setBusy(true); onPick(id) }
  return (
    <div role="group" aria-label="Add to an investigation">
      <div className="px-2.5 pb-0.5 pt-1 text-[11px] text-muted">{busy ? 'Adding…' : `Add ${subject.title} to`}</div>
      <button type="button" role="menuitem" disabled={busy} className={menuItem} onClick={() => pick(0)}><Icon.Plus size={14} />A new investigation</button>
      {(cases || []).map((c) => <button key={c.id} type="button" role="menuitem" disabled={busy} className={menuItem} onClick={() => pick(c.id)}><span className="truncate">{c.title || 'Untitled'}</span></button>)}
      {!cases && <div role="status" className="px-2.5 py-1 text-[11px] text-muted">Loading…</div>}
    </div>
  )
}

export function ReportView({ text, err, onCopy, onSave, plain: startPlain = false }) {
  const [plain, setPlain] = useState(startPlain)
  if (err) return <Say tone="danger">{err}</Say>
  if (text === undefined) return <Busy>Writing the report…</Busy>
  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center gap-2">
        <div role="group" aria-label="Show the report as" className="inline-flex rounded-lg border p-0.5 text-xs">
          {[[false, 'Page'], [true, 'Markdown']].map(([v, l]) => <button key={l} type="button" aria-pressed={plain === v} onClick={() => setPlain(v)} className={`rounded-md px-2.5 py-1 ${plain === v ? 'bg-primary font-semibold text-primary-fg' : 'text-muted hover:text-fg'}`}>{l}</button>)}
        </div>
        <span className="flex-1" />
        <Button size="sm" variant="outline" onClick={onCopy}><Icon.Copy size={13} />Copy</Button>
        <Button size="sm" variant="outline" onClick={onSave}><Icon.File size={13} />Download</Button>
      </div>
      {plain ? <pre tabIndex={0} aria-label="The report as Markdown" className="whitespace-pre-wrap break-words rounded-lg border bg-surface2 p-3 font-mono text-[11px] leading-[17px] text-fg">{text}</pre> : <Report text={text} />}
    </div>
  )
}

export function Report({ text }) {
  return (
    <div className="space-y-3 text-sm text-fg">
      {mdParts(text).map((p, i) => (p.head ? (
        <div key={i} className="overflow-x-auto rounded-lg border" tabIndex={0} role="region" aria-label="Table">
          <table className="w-full border-collapse text-xs">
            <thead><tr className="bg-surface2">{p.head.map((h, k) => <th key={k} scope="col" className="px-2 py-1.5 text-left font-semibold">{bare(h)}</th>)}</tr></thead>
            <tbody>{p.rows.map((r, k) => <tr key={k} className="border-t">{r.map((c, j) => <td key={j} className="px-2 py-1 align-top">{bare(c)}</td>)}</tr>)}</tbody>
          </table>
        </div>
      ) : <Markdown key={i} text={p.text} />))}
    </div>
  )
}

const bare = (s) => s.replace(/`([^`]*)`/g, '$1').replace(/\*\*([^*]+)\*\*/g, '$1').replace(/<br\s*\/?>/g, ' ')
