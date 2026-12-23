import { Icon } from '../../components/Icons.jsx'
import { nudgeHandoff } from '../../lib/handoff.js'
import { statesAddress } from '../../lib/k8sHandoff.js'
import { opdHowHelp, opdPlace } from '../../lib/opdPass.js'
import { How, PlaceLink } from './passParts.jsx'

// Chain: how one thing led to the next, as chips. A chip opens its value, its call and its line.
// Props: { ctx, chain: [opdChain], open: index | -1, onOpen(i), onCall(callId, scroll), at }: `at` is the moment
// of the pass, for Kubernetes States.
export default function Chain({ ctx, chain, open = -1, onOpen, onCall, at = 0 }) {
  if (!chain?.length) return null
  const c = chain[open]
  const guessed = chain.filter((x) => x.how === 'inferred').length
  return (
    <div className="mt-2.5">
      <ol className="flex flex-wrap items-center gap-1.5" aria-label="How one thing led to the next">
        {chain.map((x, i) => (
          <li key={i} className="flex min-w-0 max-w-full items-center gap-1.5">
            {i > 0 && <Icon.Arrow size={12} className="shrink-0 text-muted" aria-hidden="true" />}
            <button type="button" aria-expanded={open === i} title={opdHowHelp[x.how]} onClick={() => { onOpen?.(open === i ? -1 : i); if (open !== i && x.call) onCall?.(x.call) }}
              className={`min-w-0 truncate rounded-full border px-2.5 py-1 text-xs ${x.how === 'inferred' ? 'border-dashed' : ''} ${open === i ? 'border-primary bg-primary text-primary-fg' : 'border-primary/30 bg-primary/10 text-fg hover:bg-primary/20'}`}>
              {x.label}{x.how === 'inferred' && <span className="sr-only"> (inferred)</span>}
            </button>
          </li>
        ))}
      </ol>
      {c ? (
        <div className="mt-2 max-w-3xl rounded-lg border bg-bg px-3 py-2 text-xs">
          <div className="flex flex-wrap items-center gap-2"><strong>{c.label}</strong><How how={c.how} /></div>
          <pre className="mt-1 max-h-40 overflow-auto whitespace-pre-wrap font-mono text-[11px] leading-[18px] [overflow-wrap:anywhere]">{c.value || 'No value was recorded for this link.'}</pre>
          <div className="mt-1 flex flex-wrap items-center gap-3">
            {c.call && <button type="button" className="text-primary hover:underline" onClick={() => onCall?.(c.call, true)}>Show its call below</button>}
            {opdPlace(c) && <PlaceLink ctx={ctx} at={c} />}
            {c.uid && <StatesOf ctx={ctx} uid={c.uid} at={at} />}
          </div>
        </div>
      ) : <p className="mt-1.5 text-[11px] text-muted">{guessed === chain.length ? 'Each link is inferred from what happened around it. Press one to see it.' : guessed ? 'Each link is a value read from the operator or the API server, except the dashed ones, which are inferred. Press one to see it.' : 'Each link is a value that was read, not guessed. Press one to see it.'}</p>}
    </div>
  )
}

// A link knows its object by uid only, which Kubernetes States takes as an address too.
function StatesOf({ ctx, uid, at }) {
  if (!ctx.src) return null
  return <a href={statesAddress({ src: ctx.src, object: uid, at })} title="Show it in Kubernetes States" onClick={() => setTimeout(nudgeHandoff, 50)} className="text-[11px] font-medium text-primary hover:underline">Show it in States</a>
}
