import { useEffect, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { Time } from '../../lib/time.js'
import { k8sFit } from '../../lib/k8sApi.js'

// FitTable.jsx: could this pod run here? One row per node, one column per test of the scheduler.

// These columns are left out when every node passes them; a line says so.
const QUIET = new Set(['affinity', 'taints', 'pods', 'ports', 'other', 'spread'])

export function useFit(ctx, uid, given) {
  const [state, setState] = useState({ fit: null, error: '', of: '' })
  const src = ctx?.src
  const at = ctx?.at || null
  const nodes = ctx?.board?.nodes
  const off = !!given || !src || !uid
  useEffect(() => {
    if (off) return undefined
    const stop = new AbortController()
    k8sFit({ src, uid, at }, stop.signal)
      .then((fit) => setState({ fit, error: '', of: uid }))
      .catch((e) => { if (e.name !== 'AbortError') setState({ fit: null, error: e.message, of: uid }) })
    return () => stop.abort()
  }, [off, src, uid, at, nodes])
  if (given) return { fit: given, error: '' }
  return state.of === uid ? state : { fit: null, error: '' }
}

function Mark({ test }) {
  if (test.unknown) return <span aria-label="not known" className="text-muted">?</span>
  return test.ok
    ? <Icon.Check size={11} className="mt-0.5 shrink-0 text-success" aria-label="passes" />
    : <Icon.Close size={11} className="mt-0.5 shrink-0 text-danger" aria-label="fails" />
}

// FitTable reads the answer itself, or draws the one it is given.
export default function FitTable({ ctx, uid, fit: given, title = true }) {
  const { fit, error } = useFit(ctx, uid, given)
  if (error) return <div className="px-4 py-3 text-xs text-muted">This could not be worked out: {error}</div>
  if (!fit) return <div className="px-4 py-3 text-xs text-muted">Trying it on every node…</div>
  const nodes = fit.nodes || []
  const tests = nodes[0]?.tests || []
  const passes = (key) => nodes.every((n) => n.tests.find((t) => t.key === key)?.ok)
  const cols = tests.filter((t) => !QUIET.has(t.key) || !passes(t.key))
  const quiet = tests.filter((t) => !cols.includes(t)).map((t) => t.label.toLowerCase())
  const word = fit.scheduler
  return (
    <div data-fit-table={fit.pod}>
      {title && (
        <div className="border-b px-4 py-3">
          <h3 className="text-sm font-semibold">{fit.node ? `Could ${fit.pod} run elsewhere?` : `Could ${fit.pod} run here?`}</h3>
          <p className="text-xs text-muted">{fit.lead} A pod runs where every test passes.</p>
        </div>
      )}
      {!title && <p className="px-4 pb-1 pt-3 text-xs text-muted">{fit.lead}</p>}
      {nodes.length > 0 && (
        <div className="overflow-x-auto">
          <table className="w-full text-left text-xs">
            <thead>
              <tr className="border-b text-[11px] text-muted">
                <th scope="col" className="px-4 py-2 font-normal">Node</th>
                {cols.map((c) => <th key={c.key} scope="col" className="whitespace-nowrap px-2 py-2 font-normal">{c.label}</th>)}
              </tr>
            </thead>
            <tbody>
              {nodes.map((n) => (
                <tr key={n.uid} className={`border-b align-top ${n.fits ? 'bg-success/5' : ''}`}>
                  <th scope="row" className="whitespace-nowrap px-4 py-2 font-semibold" title={n.node}>
                    {n.short || n.node}
                    <span className="block text-[11px] font-normal text-muted">{n.here ? 'it runs here' : n.fits ? 'it fits' : ''}</span>
                  </th>
                  {cols.map((c) => {
                    const t = n.tests.find((x) => x.key === c.key)
                    if (!t) return <td key={c.key} className="px-2 py-2 text-muted">not tested</td>
                    return (
                      <td key={c.key} className="min-w-[6rem] px-2 py-2">
                        <span className={`flex items-start gap-1 ${t.ok || t.unknown ? '' : 'font-semibold text-danger'}`}><Mark test={t} /><span>{t.text}</span></span>
                      </td>
                    )
                  })}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <div className="space-y-2 px-4 py-3 text-xs">
        {quiet.length > 0 && nodes.length > 0 && <p className="text-muted">Every node also passes: {quiet.join(', ')}.</p>}
        {fit.fixes?.length === 1 && <p><span className="font-semibold">It would start if</span> <span className="text-muted">{fit.fixes[0]}.</span></p>}
        {fit.fixes?.length > 1 && (
          <div>
            <span className="font-semibold">It would start if one of these happens:</span>
            <ul className="mt-1 list-disc space-y-0.5 pl-5 text-muted">{fit.fixes.map((f) => <li key={f}>{f}</li>)}</ul>
          </div>
        )}
        {word && (
          <div className={word.agrees ? 'text-muted' : 'rounded-lg border border-warning/50 bg-warning/10 px-3 py-2'}>
            {word.text}
            <div className="mt-1 break-words font-mono text-[11px] text-muted">
              {word.at && <><Time at={word.at} format="time" />{' '}</>}{word.message}
            </div>
          </div>
        )}
      </div>
    </div>
  )
}
