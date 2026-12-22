// ValkeyEditor: Valkey commands, one a line, run in order on one connection, with the help of the
// command at the cursor under them (from the server's own COMMAND DOCS).
import { useEffect, useRef, useState } from 'react'
import { valkeyStatements } from '../../lib/dbxTokens.js'
import { keyIs } from '../../lib/dbxKeys.js'
import { commandDoc, valkeyContext } from '../../lib/dbxComplete.js'
import { CodeEditor } from './CodeEditor.jsx'
import { nameSource } from './editor/source.js'
import { errorSpot } from './editor/mark.js'

export function ValkeyEditor({ tab, conn, patch, onRun, selRef, onOpenName }) {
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
  const lines = valkeyStatements(text).map((b) => text.slice(b.start, b.end))
  const canWrap = lines.length > 1 && !lines.some((l) => /^(MULTI|EXEC|DISCARD)$/i.test(l))
  const doc = typing ? commandDoc(commands, at.words) : null
  if (selRef) {
    selRef.current = () => (api.current ? api.current.piece().sql : '')
    selRef.current.piece = () => (api.current ? api.current.piece() : { sql: '', at: 0 })
  }
  const onKey = (e) => {
    if (keyIs(e, 'run')) { e.preventDefault(); onRun() }
    if (keyIs(e, 'runAt')) { e.preventDefault(); const p = api.current.piece(true); if (p.sql) onRun(p) }
  }
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="relative min-h-0 flex-1">
        {canWrap && (
          <button type="button" onClick={() => api.current && api.current.replace(`MULTI\n${text.trim()}\nEXEC`)} title="Puts MULTI and EXEC around the commands: no other client's command runs between them."
            className="absolute bottom-2 right-3 z-10 rounded border bg-surface/90 px-1.5 py-0.5 text-[10px] hover:bg-surface2">Run as one (MULTI)</button>
        )}
        <CodeEditor ariaLabel="Valkey command" api={api} language="valkey" conn={conn} database={tab.database}
          value={text} onChange={(command) => patch({ command })} onKeyDown={onKey} onCaret={setCaret} mark={errorSpot(tab, text)}
          onRunStatement={(sql, from) => onRun({ sql, at: from })} onOpenName={onOpenName}
          placeholder={'GET foo\nHGETALL customer:100\nINFO\nSLOWLOG GET 20\nSCAN 0 MATCH users:* COUNT 100'} />
      </div>
      <div role="status" className="shrink-0 border-t bg-surface2/30 px-2 py-1 text-[11px] text-muted">
        {doc ? <CommandHelp doc={doc} /> : (
          <>One command a line, run in order. <code>KEYS</code> is refused: use <b>SCAN</b>, as the key browser does.</>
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
