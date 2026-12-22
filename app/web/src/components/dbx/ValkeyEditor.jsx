// ValkeyEditor: Valkey commands, one a line, run in order on one connection, with the help of the
// command at the cursor under them (from the server's own COMMAND DOCS).
import { useEffect, useRef, useState } from 'react'
import { valkeyStatements } from '../../lib/dbxTokens.js'
import { commandDoc, valkeyContext } from '../../lib/dbxComplete.js'
import { CodeEditor } from './CodeEditor.jsx'
import { nameSource } from './editor/source.js'
import { errorSpot } from './editor/mark.js'

export function ValkeyEditor({ tab, conn, patch, onRun, selRef }) {
  const api = useRef(null)
  const text = tab.command || ''
  const [caret, setCaret] = useState(0)
  const [commands, setCommands] = useState([])
  const connId = conn ? conn.id : ''
  const at = valkeyContext(text, Math.min(caret, text.length))
  const typing = !!(at && at.words.length)
  useEffect(() => {
    if (!connId || !typing) return undefined
    let live = true
    nameSource(connId).commands().then((c) => { if (live) setCommands(c) })
    return () => { live = false }
  }, [connId, typing])
  const doc = typing ? commandDoc(commands, at.words) : null
  if (selRef) selRef.current = () => (api.current ? api.current.selection().text.trim() : '')
  const onKey = (e) => {
    if (!(e.metaKey || e.ctrlKey) || e.key !== 'Enter') return
    e.preventDefault()
    if (!e.shiftKey) { onRun(); return }
    const sel = api.current.selection()
    const b = sel.text.trim() ? { start: sel.start, end: sel.end } : valkeyStatements(text).find((x) => sel.start >= x.start && sel.start <= x.end)
    if (b) onRun({ sql: text.slice(b.start, b.end), at: b.start })
  }
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="min-h-0 flex-1">
        <CodeEditor ariaLabel="Valkey command" api={api} language="valkey" conn={conn} database={tab.database}
          value={text} onChange={(command) => patch({ command })} onKeyDown={onKey} onCaret={setCaret} mark={errorSpot(tab, text)}
          onRunStatement={(sql, from) => onRun({ sql, at: from })}
          placeholder={'GET foo\nHGETALL customer:100\nINFO\nSLOWLOG GET 20\nSCAN 0 MATCH users:* COUNT 100'} />
      </div>
      <div role="status" className="shrink-0 border-t bg-surface2/30 px-2 py-1 text-[11px] text-muted">
        {doc ? <CommandHelp doc={doc} /> : (
          <>One command a line, run in order. Put MULTI and EXEC around them to run them as one. <code>KEYS</code> is refused: use <b>SCAN</b>, as the key browser does.</>
        )}
      </div>
    </div>
  )
}

export function CommandHelp({ doc }) {
  return (
    <div className="flex flex-wrap gap-x-3">
      <code className="max-h-9 overflow-auto text-fg">{doc.detail}</code>
      {doc.info && <span>{doc.info}</span>}
      {doc.complexity && <span title={doc.complexity}>Cost: {doc.complexity.length > 60 ? `${doc.complexity.slice(0, 60)}…` : doc.complexity}</span>}
      {doc.since && <span>Since {doc.since}</span>}
      {doc.name === 'KEYS' && <span className="text-warning">Refused here: it stops the server while it reads every key. Use SCAN.</span>}
    </div>
  )
}
