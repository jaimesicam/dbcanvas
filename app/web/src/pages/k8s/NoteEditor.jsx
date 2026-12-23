import { useState } from 'react'
import { Button, inputCls } from '../../components/ui.jsx'
import { fmtTime } from '../../lib/time.js'
import { k8sTimeApi } from '../../lib/k8sApi.js'
import { announce } from './useBoard.js'
import { Problem, Window } from './timeParts.jsx'

// NoteEditor: write a note on an object, or on a moment when there is no uid.
// Props: { ctx, uid, at, onClose }. at: the moment it is about; without one, the board's.
export default function NoteEditor({ ctx, uid, at, onClose }) {
  const obj = uid ? ctx?.model?.byKey?.get(uid) : null
  return (
    <Window title={obj ? `A note on ${obj.name}` : 'A note on this moment'} sub="Kept with the recording, for everybody who opens it." onClose={onClose}>
      <NoteForm ctx={ctx} uid={uid} at={at} onClose={onClose} />
    </Window>
  )
}

// NoteForm is the field alone, for a place that has its own frame.
export function NoteForm({ ctx, uid, at, onClose }) {
  const [text, setText] = useState('')
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const moment = at || ctx?.at || 0
  const save = async (e) => {
    e?.preventDefault()
    if (!text.trim() || busy) return
    setBusy(true); setErr('')
    try {
      const made = await k8sTimeApi.note(ctx.src, { uid: uid || undefined, at: moment || (String(ctx.src).startsWith('rec:') ? ctx.recording?.to : 0), text: text.trim() })
      announce(ctx.src, { entries: [made] })
      onClose?.()
    } catch (x) { setErr(x.message); setBusy(false) }
  }
  return (
    <form onSubmit={save} className="space-y-2">
      <textarea aria-label="Note" autoFocus rows={4} maxLength={2000} value={text} onChange={(e) => setText(e.target.value)} className={inputCls} placeholder="What you saw, or what you did"
        onKeyDown={(e) => { if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) save(e) }} />
      <Problem>{err}</Problem>
      <div className="flex items-center gap-2">
        <span className="text-xs text-muted">{moment ? `At ${fmtTime(moment)}` : 'At this moment'}</span>
        <span className="ml-auto flex gap-2"><Button type="button" size="sm" variant="outline" onClick={onClose}>Cancel</Button><Button type="submit" size="sm" disabled={!text.trim() || busy}>{busy ? 'Saving…' : 'Save the note'}</Button></span>
      </div>
    </form>
  )
}
