import { useEffect, useState } from 'react'
import { plural } from '../../lib/opsShell.js'
import { DBChecks, DBFacts, DBGroups, DBJoins } from './DBFacts.jsx'
import DBMembers from './DBMembers.jsx'
import DBRecovery from './DBRecovery.jsx'
import { Loaded, Nothing, Panel, Tone } from './bits.jsx'
import useTab from './useTab.js'

// DatabaseTab: what the databases say about themselves, one block per cluster: their members, the groups
// they form, that beside Kubernetes' view, how to recover, and single facts with their lines.

const HOW = {
  pxc: 'From each member’s saved state, its log and its summary.',
  ps: 'From each member’s log and summary, and the operator’s labels.',
  psmdb: 'From the members’ logs, their summaries and the custom resource.',
  pg: 'From Patroni’s list, pg_gather and the members’ logs.',
  pgo: 'From Patroni’s list, pg_gather and the members’ logs.',
  cnpg: 'From the Cluster’s status and the members’ logs.',
  everest: 'From the DatabaseCluster, and the operator’s resource and members beneath it.',
}

function View({ ctx, v, many }) {
  const [step, setStep] = useState(0) // the recovery is opened by its button above
  useEffect(() => { if (step) document.getElementById(`ops-recovery-${v.cluster}`)?.scrollIntoView({ block: 'start' }) }, [step, v.cluster])
  return (
    <section aria-label={v.title} className="space-y-4">
      <Panel title={v.title} sub={HOW[v.engine]}>
        <p className="text-sm"><Tone tone={v.tone} className="!items-baseline"><span className={many ? '' : 'font-medium'}>{ctx.fmt.inZone(v.lead)}</span></Tone></p>
        {v.note && <p className="mt-1.5 text-xs text-muted">{ctx.fmt.inZone(v.note)}</p>}
        {v.recover?.steps?.length > 0 && <button type="button" className="mt-2 block text-xs font-medium text-primary hover:underline" onClick={() => setStep((n) => n + 1)}>{v.recover.needed ? 'How to bring it back' : 'Recovery steps for this operator'}</button>}
      </Panel>
      {v.recover?.needed && <DBRecovery ctx={ctx} v={v} asked={step} />}
      <DBMembers ctx={ctx} v={v} />
      <DBGroups ctx={ctx} v={v} />
      <DBJoins ctx={ctx} v={v} />
      <DBFacts ctx={ctx} v={v} />
      <DBChecks ctx={ctx} v={v} />
      {v.recover && !v.recover.needed && <DBRecovery ctx={ctx} v={v} asked={step} />}
    </section>
  )
}

export function DatabaseViews({ ctx, views }) {
  if (!views?.length) return <Panel><Nothing>The capture holds no database that this page can read. Objects has everything that was captured.</Nothing></Panel>
  return (
    <div className="space-y-8">
      {views.length > 1 && <p className="text-xs text-muted">{plural(views.length, 'cluster')} in this capture. Pick one at the top to see it alone.</p>}
      {views.map((v) => <View key={v.cluster} ctx={ctx} v={v} many={views.length > 1} />)}
    </div>
  )
}

export default function DatabaseTab({ ctx }) {
  const tab = useTab(ctx, 'database')
  return <Loaded tab={tab} what="the databases">{(d) => <DatabaseViews ctx={ctx} views={d.views} />}</Loaded>
}
