// OpenInExplorer: the button on a statement another tool shows. It opens the statement in a Database
// Explorer tab on the server it came from and runs nothing (lib/dbxOpen.js has the rules).
//   OpenInExplorer  from, engine, text and what else evidenceTab takes; nothing is drawn when the
//                   text is not a statement of an engine the Explorer speaks
//   StatementsHere  every statement found in a piece of text, each with its button
import { useMemo, useState } from 'react'
import { evidenceTab, statementsIn } from '../../lib/dbxOpen.js'
import { nudgeHandoff, sendHandoff } from '../../lib/handoff.js'

export function openInExplorer(tab) {
  sendHandoff('dex-open', JSON.stringify(tab))
  location.hash = 'database-explorer'
  nudgeHandoff()
}

const HINT = 'Open this statement in a Database Explorer tab, on the server it came from. It is not run there.'

export function OpenInExplorer({ className = '', label = 'Open in Explorer', ...source }) {
  const tab = evidenceTab(source)
  if (!tab) return null
  return (
    <button type="button" title={HINT} className={`whitespace-nowrap text-primary hover:underline ${className}`}
      onClick={(e) => { e.stopPropagation(); openInExplorer(tab) }}>{label}</button>
  )
}

export function StatementsHere({ text, engine, title = 'Statements in it', ...source }) {
  const list = useMemo(() => statementsIn(text, engine), [text, engine])
  if (!list.length) return null
  return (
    <div className="text-[11px]">
      <div className="mb-0.5 font-semibold text-muted">{title}</div>
      <ul className="space-y-1">
        {list.slice(0, 20).map((s, i) => (
          <li key={i} className="flex items-baseline gap-2">
            <span className="min-w-0 flex-1 truncate font-mono text-fg" title={s.text}>{s.text.replace(/\s+/g, ' ').slice(0, 200)}</span>
            {s.where && <span className="shrink-0 text-muted">{s.where}</span>}
            <OpenInExplorer {...source} {...s} database={s.database || source.database} className="shrink-0" />
          </li>
        ))}
      </ul>
      {list.length > 20 && <p className="mt-1 text-muted">The first 20 of {list.length}.</p>}
    </div>
  )
}

const TEXT_MAX = 16 << 20

// StatementsOf reads a kept file when it is asked for, and lists the statements in it. fetchText
// returns its text; size is its size in bytes.
export function StatementsOf({ fetchText, size = 0, engine, ...source }) {
  const [state, setState] = useState(null) // { busy } | { text } | { err }
  if (size > TEXT_MAX) return null
  const read = async () => {
    setState({ busy: true })
    try { setState({ text: await fetchText() }) } catch (e) { setState({ err: e.message }) }
  }
  if (!state) return <button type="button" className="block text-left text-[10px] text-primary hover:underline" onClick={read}>Statements in it</button>
  if (state.busy) return <p role="status" className="text-[10px] text-muted">Reading the statements.</p>
  if (state.err) return <p className="text-[10px] text-danger">Could not read it: {state.err}</p>
  return statementsIn(state.text, engine).length
    ? <StatementsHere {...source} engine={engine} text={state.text} />
    : <p className="text-[10px] text-muted">No statement was found in it.</p>
}
