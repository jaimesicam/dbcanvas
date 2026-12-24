import { CiteLink, Fold, ObjLink, Panel, Row, Severity, linkCls } from './bits.jsx'

export function Finding({ ctx, f }) {
  return (
    <li className="space-y-0.5 text-[13px]">
      <div className="flex flex-wrap items-baseline gap-x-2"><Severity severity={f.severity} /><span className="font-medium">{ctx.fmt.inZone(f.title)}</span>{f.obj && <ObjLink ctx={ctx} obj={f.obj} className="text-xs" />}</div>
      {f.detail && <p className="whitespace-pre-wrap text-xs text-muted [overflow-wrap:anywhere]">{ctx.fmt.inZone(f.detail)}</p>}
      {f.evidence?.length > 0 && <div className="flex flex-wrap gap-x-3">{f.evidence.slice(0, 3).map((c, i) => <CiteLink key={i} ctx={ctx} cite={c} />)}</div>}
    </li>
  )
}

export function AsideList({ ctx, problems }) {
  const undo = async (p) => {
    try { await ctx.api.mark(p.sig, false); ctx.reload(); ctx.notify(`“${p.title}” is back among the problems.`, 'ok') } catch (e) { ctx.notify(`Not changed: ${e.message}`, 'danger') }
  }
  return (
    <ul className="space-y-2 text-[13px]">
      {problems.map((p) => (
        <li key={p.id}><button type="button" className={linkCls} onClick={() => ctx.openProblem(p.id)}>{p.title}</button>
          <span className="block text-xs text-muted">“{p.aside.reason}”{p.aside.by ? `, ${p.aside.by}` : ''}{p.aside.at ? `, ${ctx.fmt.short(p.aside.at)}` : ''} <button type="button" className={`${linkCls} ml-1`} onClick={() => undo(p)}>Put it back</button></span></li>
      ))}
    </ul>
  )
}

// Folds: what is fine, expected or without a cause yet, each a line that opens.
export default function Folds({ ctx }) {
  const { folds = [], findings = [], problems } = ctx.report
  const aside = problems.filter((p) => p.aside)
  const by = new Map(findings.map((f) => [f.id, f]))
  const list = folds.filter((f) => f.key !== 'aside' && (f.text || f.lines?.length || f.ids?.length))
  // Nothing is hidden by the grouping: a problem set aside has its line, whoever wrote the others.
  if (aside.length) list.push({ key: 'aside', label: 'Set aside', text: folds.find((f) => f.key === 'aside')?.text || aside.map((p) => p.title).join(' · ') })
  if (!list.length) return null
  return (
    <Panel pad={false}>
      {list.map((f) => {
        const mine = (f.ids || []).map((id) => by.get(id)).filter(Boolean)
        const shown = mine.filter((x) => ctx.matches(x.obj, x.severity))
        const more = f.key === 'aside' || mine.length > 0 || f.lines?.length > 0
        const line = <span className="inline-grid w-full grid-cols-1 gap-x-3 sm:grid-cols-[160px_1fr]"><span className="font-normal text-muted">{f.label}</span><span className="font-normal text-fg">{ctx.fmt.inZone(f.text)}</span></span>
        return (
          <Row key={f.key + f.label}>
            {!more ? <div className="pl-5">{line}</div> : (
              <Fold title={line} className="[&>button>span]:font-normal">
                {f.key === 'aside' ? <AsideList ctx={ctx} problems={aside} /> : (
                  <div className="space-y-2">
                    {shown.length > 0 && <ul className="space-y-2.5">{shown.map((x) => <Finding key={x.id} ctx={ctx} f={x} />)}</ul>}
                    {mine.length > shown.length && <p className="text-xs text-muted">{mine.length - shown.length} more, hidden by what the page is set to show.</p>}
                    {f.lines?.length > 0 && <ul className="space-y-0.5 font-mono text-[11px] text-muted">{f.lines.map((l, i) => <li key={i} className="[overflow-wrap:anywhere]">{l}</li>)}</ul>}
                  </div>
                )}
              </Fold>
            )}
          </Row>
        )
      })}
    </Panel>
  )
}
