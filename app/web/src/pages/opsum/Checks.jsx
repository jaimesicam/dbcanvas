import { Icon } from '../../components/Icons.jsx'
import { Dot } from './bits.jsx'

const SAYS = { good: 'good', warn: 'take note', bad: 'failing', none: 'not in the capture' }
const MARK = { warn: ['StatusWarn', 'text-warning'], bad: ['StatusCrit', 'text-danger'] }

// Checks: the seven checks, each a state in words and a hint, leading to its tab.
export default function Checks({ ctx }) {
  const tiles = ctx.report.tiles || []
  if (!tiles.length) return null
  return (
    <ul aria-label="Checks" className="grid grid-cols-2 gap-2.5 min-[640px]:grid-cols-4 min-[1080px]:grid-cols-7">
      {tiles.map((t) => {
        const [icon, ink] = MARK[t.tone] || []
        const I = icon && Icon[icon]
        const body = (
          <>
            <span className="flex items-center gap-1.5 text-xs text-muted"><Dot tone={t.tone} />{t.label}<span className="sr-only">: {SAYS[t.tone] || t.tone}.</span>{I && <I size={13} aria-hidden="true" className={`ml-auto ${ink}`} />}</span>
            <span className={`block text-[15px] font-semibold leading-snug ${t.tone === 'none' ? 'text-muted' : ''}`}>{ctx.fmt.inZone(t.value)}</span>
            {t.hint && <span className="block text-[11px] text-muted [overflow-wrap:anywhere]">{ctx.fmt.inZone(t.hint)}</span>}
          </>
        )
        const look = 'ui-card flex h-full w-full flex-col justify-start rounded-xl border bg-surface px-3 py-2.5 text-left'
        return <li key={t.key}>{t.tab && t.tab !== 'overview' ? <button type="button" onClick={() => ctx.setTab(t.tab)} className={`${look} transition hover:border-primary/50`}>{body}</button> : <div className={look}>{body}</div>}</li>
      })}
    </ul>
  )
}
