import { useEffect, useState } from 'react'
import { Card, Badge } from '../ui.jsx'
import { pktApi } from '../../lib/pktApi.js'
import { pktExpectState } from '../../lib/pktViews.js'

// ExpectReport is what a capture with a recipe or an action was expected to show, against
// what it shows (spec 10.3, GET /expect): one line each, pass, fail or unknown (no checker
// could tell), and "approximate" where the answer was worked out from packets rather than
// read from a chain. The action's own record is above it: what ran where, and whether the
// password was seen in the clear at any tap.
export function ExpectReport({ cap }) {
  const [rep, setRep] = useState(null)
  const [err, setErr] = useState('')
  const want = cap?.state === 'ready' && (cap?.recipe || cap?.action)
  useEffect(() => {
    setRep(null); setErr('')
    if (!want) return
    let gone = false
    pktApi.expect(cap.id).then((r) => { if (!gone) setRep(r) }).catch((e) => { if (!gone) setErr(e.status === 404 ? '' : e.message) })
    return () => { gone = true }
  }, [cap?.id, want]) // eslint-disable-line react-hooks/exhaustive-deps
  if (!want) return null
  return <ExpectCard cap={cap} rep={rep} err={err} />
}

export function ExpectCard({ cap, rep, err }) {
  const a = cap?.action
  const unknown = (rep?.results || []).filter((r) => r.state !== 'pass' && r.state !== 'fail').length
  return (
    <Card
      title="Expected and seen"
      subtitle={cap?.recipe ? `Recipe ${cap.recipe}` : 'This capture follows no recipe: only its action is shown.'}
      action={rep ? (
        <span className="flex flex-wrap gap-1.5 text-xs">
          <Badge tone={rep.pass ? 'success' : 'muted'}>✓ {rep.pass} pass</Badge>
          <Badge tone={rep.fail ? 'danger' : 'muted'}>✕ {rep.fail} fail</Badge>
          {unknown > 0 && <Badge tone="muted">? {unknown} unknown</Badge>}
        </span>
      ) : null}
    >
      {a && <ActionLine a={a} />}
      {err && <p role="alert" className="text-xs text-danger"><span aria-hidden="true">✕ </span>{err}</p>}
      {cap?.recipe && !rep && !err && <div className="h-12 animate-pulse rounded-lg bg-surface2" />}
      {rep && rep.results?.length === 0 && <p className="text-xs text-muted">The recipe names no expectations.</p>}
      {rep && rep.results?.length > 0 && (
        <div className="overflow-x-auto">
          <table className="w-full min-w-[560px] border-separate border-spacing-0 rounded-md border text-xs">
            <thead>
              <tr className="bg-surface2">
                <th scope="col" className="w-[34%] px-2 py-1.5 text-left font-semibold">Expected</th>
                <th scope="col" className="px-2 py-1.5 text-left font-semibold">Seen</th>
                <th scope="col" className="w-24 px-2 py-1.5 text-left font-semibold">Verdict</th>
              </tr>
            </thead>
            <tbody>
              {rep.results.map((r, i) => {
                const st = pktExpectState(r.state)
                return (
                  <tr key={i}>
                    <th scope="row" className="border-t px-2 py-1.5 text-left align-top font-normal">
                      {r.expect}
                      {r.note && <span className="block text-[11px] text-muted">{r.note}</span>}
                    </th>
                    <td className="border-t px-2 py-1.5 align-top">
                      {r.seen}
                      {(r.by || r.approximate) && (
                        <span className="block text-[11px] text-muted">
                          {r.by ? `by ${r.by}` : ''}
                          {r.approximate && <span className="text-warning">{r.by ? ' · ' : ''}≈ approximate: worked out from packets, not read from a chain</span>}
                        </span>
                      )}
                    </td>
                    <td className={`border-t px-2 py-1.5 align-top font-semibold text-${st.tone}`}>
                      <span aria-hidden="true">{st.mark} </span>{st.word}{r.approximate ? ' ≈' : ''}
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      )}
    </Card>
  )
}

function ActionLine({ a }) {
  const tone = { done: 'success', failed: 'danger', cut: 'warning', running: 'primary', waiting: 'muted' }[a.state] || 'muted'
  return (
    <div className="mb-3 space-y-1 rounded-md border bg-bg px-2 py-1.5 text-xs">
      <div className="flex flex-wrap items-center gap-2">
        <span className="font-medium">Action</span>
        <Badge tone={tone}>{a.state}</Badge>
        <span>{`${a.kind}${a.user ? ` as ${a.user}` : ''} on ${a.node}${a.target ? ` → ${a.target}` : ''}${a.tls ? ' · TLS' : ' · no TLS'}`}</span>
        {a.state !== 'waiting' && a.state !== 'running' && <span className="text-muted">exit {a.exit}</span>}
      </div>
      {a.command && <code className="block overflow-x-auto whitespace-nowrap rounded bg-surface2 px-1 font-mono text-[11px] text-muted">{a.command}</code>}
      {a.error && <p className="text-danger"><span aria-hidden="true">✕ </span>{a.error}</p>}
      {a.secretChecked && (a.secretSeenAt?.length
        ? <p className="text-warning"><span aria-hidden="true">! </span>{`The password crossed in the clear at ${a.secretSeenAt.join(', ')} (masked in every view).`}</p>
        : <p className="text-muted">The password was looked for in every tap and not found in the clear.</p>)}
    </div>
  )
}
