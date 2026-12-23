import { useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { fmtDateTime, fmtTime, useTimeZone } from '../../lib/time.js'
import { k8sTimeApi } from '../../lib/k8sApi.js'
import { momentOf } from '../../lib/k8sTime.js'
import { announce } from './useBoard.js'
import { Problem } from './timeParts.jsx'

// NotesOf: the notes pinned to an object, or to moments when there is no uid. Props: { ctx, uid }.
export default function NotesOf({ ctx, uid }) {
  useTimeZone()
  const [err, setErr] = useState('')
  const notes = uid ? ctx?.annotations?.get(uid) || [] : (ctx?.entries || []).filter((e) => e.op === 'note' && !e.uid)
  if (!notes.length) return null
  const forget = async (seq) => {
    setErr('')
    try { await k8sTimeApi.forget(ctx.src, seq); announce(ctx.src, { dropped: [seq] }) } catch (e) { setErr(e.message) }
  }
  return (
    <ul aria-label="Notes" className="max-h-40 shrink-0 overflow-auto border-b bg-primary/5">
      {notes.map((n) => (
        <li key={n.seq} className="group flex items-start gap-2 px-3 py-1.5 text-xs">
          <Icon.Chat size={12} className="mt-0.5 shrink-0 text-primary" />
          <span className="min-w-0 flex-1 whitespace-pre-wrap break-words">{n.text}
            <button type="button" title={`Go to ${fmtDateTime(momentOf(n))}`} onClick={() => ctx.goTo?.(momentOf(n))} className="ml-1.5 text-muted hover:text-primary hover:underline">{[n.by, fmtTime(momentOf(n))].filter(Boolean).join(', ')}</button>
          </span>
          <button type="button" aria-label="Remove this note" title="Remove this note" onClick={() => forget(n.seq)} className="shrink-0 rounded p-0.5 text-muted opacity-60 hover:bg-surface2 hover:opacity-100"><Icon.Close size={11} /></button>
        </li>
      ))}
      {err && <li className="px-3 py-1"><Problem>{err}</Problem></li>}
    </ul>
  )
}
