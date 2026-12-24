import { Icon } from '../../components/Icons.jsx'
import { Button } from '../../components/ui.jsx'
import { LinkText, Panel, linkCls } from './bits.jsx'

const toMissing = () => {
  const el = document.getElementById('ops-cannot')
  const fold = el?.querySelector('button[aria-expanded="false"]')
  if (el?.dataset.folded && fold) fold.click()
  el?.scrollIntoView({ block: 'start', behavior: 'smooth' })
  el?.querySelector('button')?.focus({ preventScroll: true })
}

// Account: the paragraph the page opens on. A piece of it that is about a problem leads there.
export default function Account({ ctx }) {
  const { account: a, missing = [], problems } = ctx.report
  const z = ctx.fmt.inZone
  const known = new Set(problems.map((p) => p.id))
  return (
    <Panel className="shadow-sm">
      <div className="flex flex-wrap items-start justify-between gap-2">
        <h2 className="text-xs text-muted">What this capture says{a.headline ? ` · ${a.headline}` : ''}</h2>
        <Button size="sm" variant="ghost" onClick={() => ctx.copyNote()} title="The account, the problems, what to do and what to ask for, as Markdown. Names only, no secrets."><Icon.Copy size={13} /> Copy as a case note</Button>
      </div>
      <p className="mt-1 max-w-[1120px] text-base leading-6">
        {(a.pieces?.length ? a.pieces : [{ t: a.plain || 'The account of this capture could not be written.' }]).map((p, i) => (p.problem && known.has(p.problem)
          ? <LinkText key={i} title="Open this problem" onClick={() => ctx.openProblem(p.problem)} className={`underline decoration-primary/40 decoration-1 underline-offset-4 hover:decoration-primary ${p.bold ? 'font-semibold' : ''}`}>{z(p.t)}</LinkText>
          : p.bold ? <b key={i} className="font-semibold">{z(p.t)}</b> : <span key={i}>{z(p.t)}</span>))}
      </p>
      <p className="mt-2 flex flex-wrap gap-x-2 gap-y-1 text-[13px] text-muted">
        {a.read && <span>{z(a.read)}</span>}
        {missing.length > 0 && <button type="button" className={linkCls} onClick={toMissing}>{missing.length} {missing.length === 1 ? 'thing' : 'things'} this capture cannot tell you</button>}
        {a.aside && <span>{a.aside.replace(/\.$/, "")}.</span>}
      </p>
    </Panel>
  )
}
