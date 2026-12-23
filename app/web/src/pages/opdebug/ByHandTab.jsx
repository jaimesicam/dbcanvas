import { Button } from '../../components/ui.jsx'
import { fmtDateTime } from '../../lib/time.js'
import { connectLines, dlvScript, kubectlDone, useDone, watchLines } from '../../lib/opdDo.js'
import { Code, CopyButton, H, Panel, Say, saveText } from './doParts.jsx'

// ByHandTab: what this page does, as commands for a shell. Props: { ctx }
export default function ByHandTab({ ctx }) {
  const mine = useDone(ctx?.src)
  if (!ctx?.target) return null
  return <ByHand target={{ ...ctx.target, buildDir: ctx.target.buildDir || BUILD(ctx.target.operator) }} markers={ctx.state?.markers || []} done={kubectlDone(mine, ctx.log)} onMarkers={() => ctx.setTab?.('step')} />
}

const REPO = { pxc: 'percona-xtradb-cluster-operator', ps: 'percona-server-mysql-operator', psmdb: 'percona-server-mongodb-operator', pg: 'percona-postgresql-operator' }
const BUILD = (op) => (REPO[op] ? `/go/src/github.com/percona/${REPO[op]}` : '')

export function ByHand({ target, markers, done, onMarkers }) {
  const can = target.level !== 'watch'
  const script = dlvScript(markers, target)
  const connect = connectLines(target)
  const watch = watchLines(target)
  const off = markers.filter((m) => m.off).length
  const all = done.flatMap((d) => [`# ${fmtDateTime(d.at)} ${d.label}`, ...d.lines]).join('\n')
  return (
    <div className="space-y-3">
      <p className="text-xs text-muted">Everything here works without DBCanvas: the markers as commands for Delve, the Go debugger the operator runs under, and what was done to the cluster as kubectl.</p>
      <div className="grid items-start gap-3 min-[1100px]:grid-cols-2">
        {can ? (
          <Panel title="The markers as a Delve script" sub={`Save it as markers.dlv. A trace prints and lets the operator run; a break stops it.${off ? ` ${off} switched off ${off === 1 ? 'is' : 'are'} left out.` : ''}`}
            action={<Button size="sm" variant="outline" onClick={() => saveText('markers.dlv', script)}>Download</Button>}>
            <Code text={script} label="the Delve script" max="max-h-[28rem]" />
            {!markers.length && <p className="mt-2 text-xs text-muted">Markers set on the Step tab or by a recipe appear here. <button type="button" className="text-primary hover:underline" onClick={onMarkers}>Go to Step</button></p>}
          </Panel>
        ) : (
          <Panel title="Watch it from a shell" sub="This operator runs its release build: it can be watched, not debugged.">
            {watch.length ? <Lines rows={watch} /> : <p className="text-xs text-muted">Follow the log of the operator’s pod with kubectl logs. Its passes are counted on its metrics address, /metrics.</p>}
          </Panel>
        )}
        <div className="min-w-0 space-y-3">
          {can && (
            <Panel title="Connect to the same debugger" sub="Leave this page’s session first (Detach, in its session menu): two clients of one Delve stop each other’s operator.">
              {connect.length ? <Lines rows={connect} /> : <p className="text-xs text-muted">The address of the debugger is not known.</p>}
              <Say tone="warn" className="mt-3">Connecting stops the operator until the script’s last line, <code className="font-mono">continue</code>. While it is stopped, nothing in the cluster is managed. To leave, press Ctrl+C and <code className="font-mono">p</code>, then type <code className="font-mono">clearall</code> and <code className="font-mono">exit -c</code>, which lets it run on.</Say>
            </Panel>
          )}
          {can && watch.length > 0 && <Panel title="Watch it from a shell"><Lines rows={watch} /></Panel>}
          <Panel title="What was done in this session" sub="Each change made to the cluster from this page, as the kubectl line it was."
            action={done.length > 0 && <CopyButton text={all} title="Copy all of them" />}>
            {done.length ? (
              <ol className="space-y-2.5">
                {done.map((d, i) => <li key={`${d.at}-${i}`} className="space-y-1"><div className="text-xs text-muted">{`${d.at ? fmtDateTime(d.at) : ''} ${d.label}`.trim()}</div><Code text={d.lines.join('\n')} label={`the commands of ${d.label}`} max="max-h-40" /></li>)}
              </ol>
            ) : <p className="text-xs text-muted">Nothing was changed yet. What Make it reconcile runs is listed here.</p>}
          </Panel>
        </div>
      </div>
    </div>
  )
}

const Lines = ({ rows }) => <ul className="space-y-2.5">{rows.map((r) => <li key={r.label} className="space-y-1"><H>{r.label}</H><Code text={r.text} label={`the commands: ${r.label}`} max="max-h-40" /></li>)}</ul>
