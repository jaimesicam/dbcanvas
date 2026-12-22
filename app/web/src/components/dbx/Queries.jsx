// Queries: "Show the queries", the statements behind an answer, each one opened in a query tab to be
// run by hand. One is a text, or {text, database, connectionId} where the server says which of its
// members it was read on (app/dexasked.go). conn and database are where the page itself is.
import { createContext, useContext } from 'react'
import { copyText } from '../../lib/dbxApi.js'

// QueriesHere is what the Explorer's page gives: {openTab, conns, conn, database}.
export const QueriesHere = createContext(null)

// queryTab is a statement as a tab's fields, on its own connection. It is not run.
export function queryTab(q, { conns = [], conn, database = '' } = {}) {
  const on = (q.connectionId && conns.find((c) => c.id === q.connectionId)) || conn
  if (!on) return null
  const text = q.text.replace(/;\s*$/, '')
  return { connectionId: on.id, database: q.database || database || '', title: 'By hand', [on.engine === 'mongodb' || on.engine === 'valkey' ? 'command' : 'sql']: text }
}

const MARK = { mongodb: '', valkey: '' }

export function Queries({ list, more = 0, conn, database, say, label = 'Show the queries' }) {
  const here = useContext(QueriesHere)
  const seen = new Set()
  const all = (list || []).filter(Boolean).map((q) => (typeof q === 'string' ? { text: q } : q)).filter((q) => { const k = `${q.database || ''}\u0000${q.text}`; if (seen.has(k)) return false; seen.add(k); return true })
  if (!all.length) return null
  const at = { conns: (here && here.conns) || [], conn: conn || (here && here.conn), database: database ?? (here && here.database) }
  const end = MARK[(at.conn || {}).engine] ?? ';'
  const lines = all.map((q) => `${q.text.replace(/;\s*$/, '')}${end}`)
  return (
    <details className="text-xs text-muted">
      <summary className="cursor-pointer select-none hover:text-fg">{label}</summary>
      <ul className="mt-1 max-h-64 divide-y overflow-auto rounded border bg-bg">
        {all.map((q, i) => {
          const tab = here && here.openTab ? queryTab(q, at) : null
          return (
            <li key={i} className="flex items-start gap-2 p-1.5">
              <pre className="min-w-0 flex-1 whitespace-pre-wrap break-words font-mono text-[11px] text-fg">{lines[i]}</pre>
              {tab && <button type="button" className="shrink-0 text-primary hover:underline" title={`In a query tab${q.database ? `, in ${q.database}` : ''}. It is not run.`} onClick={() => here.openTab(tab)}>Open in a tab</button>}
            </li>
          )
        })}
      </ul>
      <div className="mt-1 flex gap-3">
        <button type="button" className="underline" onClick={async () => { const ok = await copyText(lines.join('\n')); if (say) say(ok ? 'Copied.' : 'The browser did not allow the copy.') }}>Copy {all.length > 1 ? 'all' : ''}</button>
        {more > 0 && <span>{more.toLocaleString('en')} more like these were run.</span>}
      </div>
    </details>
  )
}
