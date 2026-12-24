import { useEffect, useState } from 'react'
import { releaseText } from '../../lib/opsOperator.js'
import { Excerpt, Failed, Waiting, linkCls, mono } from './bits.jsx'

// OperatorCode: the statement that writes a message, with the lines around it, from the source of the
// operator's release. The server fetches that once and keeps it.
//   { ctx, op, g }

export function CodeBody({ ctx, code }) {
  const [at, setAt] = useState(0)
  const p = code.places[at] || code.places[0]
  const debug = () => ctx.openDebugger({ log: code.sample, operator: code.operator, ...(p ? { file: p.file, line: p.line } : {}) })
  return (
    <div className="mt-2 rounded-lg border px-3 py-2.5 text-xs">
      {code.note && <p className={p ? 'mb-2 text-muted' : ''}>{code.note.trim()}</p>}
      {p && (
        <>
          <div className="flex flex-wrap items-baseline gap-x-3 gap-y-0.5"><span className={`${mono} font-semibold [overflow-wrap:anywhere]`}>{p.file}:{p.line}</span>{p.func && <span className={`${mono} text-muted`}>{p.func}</span>}</div>
          <p className="text-muted">{p.says}</p>
          <Excerpt lines={p.lines} />
        </>
      )}
      {!p && code.file && <p className={`${mono} mt-1 font-semibold`}>{code.file}:{code.line} <span className="font-normal text-muted">{code.func}</span></p>}
      {code.places.length > 1 && (
        <div role="group" aria-label="Places that could have written it" className="mt-2">
          <span className="text-muted">{code.places[0].sure ? 'What it went through, or could also be:' : 'Places that could have written it:'}</span>
          <ul>{code.places.map((x, i) => (
            <li key={`${x.file}:${x.line}`}><button type="button" aria-pressed={x === p} title={x.says} onClick={() => setAt(i)} className={`${mono} text-left [overflow-wrap:anywhere] hover:underline ${x === p ? 'font-semibold text-fg' : 'text-primary'}`}>{x.file}:{x.line}{x.func ? `  ${x.func}` : ''}</button></li>
          ))}</ul>
        </div>
      )}
      <div className="mt-2 flex flex-wrap items-baseline gap-x-4 gap-y-1">
        {code.repo && <span className="text-muted">Source: {code.repo}, {releaseText(code)}</span>}
        {p?.url && <a className={linkCls} href={p.url} target="_blank" rel="noreferrer">Open on GitHub</a>}
        {p && <button type="button" className={linkCls} onClick={() => ctx.copy(`${p.file}:${p.line}`, 'The place is copied.')}>Copy the place</button>}
        <button type="button" className={linkCls} title="On a cluster with this operator that DBCanvas can debug" onClick={debug}>Open in the Operator debugger</button>
      </div>
    </div>
  )
}

export default function OperatorCode({ ctx, op, g }) {
  const [got, setGot] = useState({ code: null, error: '' })
  const [n, setN] = useState(0)
  const { api } = ctx
  useEffect(() => {
    const stop = new AbortController()
    setGot({ code: null, error: '' })
    api.operatorCode(g.id, stop.signal).then((code) => setGot({ code, error: '' })).catch((e) => { if (!stop.signal.aborted) setGot({ code: null, error: e.message }) })
    return () => stop.abort()
  }, [api, g.id, n])
  if (got.error) return <div className="mt-2"><Failed error={got.error} onAgain={() => setN((x) => x + 1)} /></div>
  if (!got.code) return <Waiting>{op.code && !op.code.have ? `Fetching the source of ${op.code.repo}, ${releaseText(op.code)}, from GitHub. This happens once…` : 'Looking through the source…'}</Waiting>
  return <CodeBody ctx={ctx} code={got.code} />
}
