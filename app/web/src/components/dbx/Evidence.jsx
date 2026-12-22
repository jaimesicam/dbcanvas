// SendEvidence: keep what is shown, a lock picture, a plan or a comparison, in the notebook, an
// investigation or on the Scratchboard, with its content (lib/dbxOut.js).
//   title        what it is called there
//   cells()      its content as notebook cells, made when it is sent
//   say(text)    a toast; without one the answer is shown beside the control
//   back         the label of the Scratchboard's way back
import { useState } from 'react'
import { inputCls } from '../ui.jsx'
import { casesApi } from '../../lib/casesApi.js'
import { sendEvidence } from '../../lib/dbxOut.js'

export function SendEvidence({ title, cells, say, back, label = 'Keep or send' }) {
  const [cases, setCases] = useState(null)
  const [busy, setBusy] = useState(false)
  const [msg, setMsg] = useState('')
  const tell = (t) => { if (say) say(t); else setMsg(t) }
  // Read when the control is reached, so a page of these asks for nothing.
  const load = () => { if (cases === null) { setCases([]); casesApi.list().then((r) => setCases(r.cases || [])).catch(() => {}) } }
  const go = async (to) => {
    if (!to) return
    setBusy(true); setMsg('')
    try { const t = await sendEvidence(to, { title, cells: cells(), back }); if (t) tell(t) } catch (e) { tell(e.message) } finally { setBusy(false) }
  }
  return (
    <span className="inline-flex shrink-0 items-center gap-2 text-xs">
      <select aria-label={`${label}: ${title}`} value="" disabled={busy} onFocus={load} onMouseEnter={load} onChange={(e) => go(e.target.value)}
        className={`${inputCls} w-auto max-w-[150px] py-0.5 text-xs`} title="Keep it with its content. Passwords are masked.">
        <option value="">{busy ? 'Sending…' : `${label}…`}</option>
        <option value="notebook">Notebook</option>
        <option value="board">Scratchboard</option>
        <option value="case">New investigation</option>
        {(cases || []).length > 0 && <optgroup label="Investigations">{cases.slice(0, 30).map((c) => <option key={c.id} value={`case:${c.id}`}>{c.title}</option>)}</optgroup>}
      </select>
      {msg && <span role="status" className="text-muted">{msg}</span>}
    </span>
  )
}
