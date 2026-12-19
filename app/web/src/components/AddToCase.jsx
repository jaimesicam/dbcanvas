import { useState } from 'react'
import { casesApi } from '../lib/casesApi.js'

// AddToCase puts the item a reader has open into a case (pages/CaseAnalysis.jsx): a new one,
// or one of yours. `getFile` returns the File to add (fetching it if need be).
export default function AddToCase({ getFile, label = 'Add to an investigation' }) {
  const [open, setOpen] = useState(false)
  const [cases, setCases] = useState(null)
  const [msg, setMsg] = useState('')
  const show = async () => {
    setOpen(!open); setMsg('')
    if (!cases) casesApi.list().then((r) => setCases(r.cases || [])).catch((e) => setMsg(e.message))
  }
  const add = async (id) => {
    setMsg('Adding…')
    try {
      let cid = id
      if (!cid) cid = (await casesApi.create('')).id
      const file = await getFile()
      const r = await casesApi.add(cid, { files: [file] })
      setMsg(r.skipped?.length ? r.skipped.join('; ') : 'Added.')
      setCases(null)
      return cid
    } catch (e) { setMsg(e.message) }
  }
  return (
    <span className="relative">
      <button type="button" onClick={show} className="rounded-md border px-2 py-1 text-xs hover:bg-surface2">{label}</button>
      {open && (
        <div className="absolute right-0 z-30 mt-1 w-64 rounded-md border bg-surface p-1 text-xs shadow-lg">
          <button type="button" className="block w-full rounded px-2 py-1 text-left hover:bg-surface2" onClick={() => add(0)}>A new investigation</button>
          {(cases || []).map((c) => (
            <button key={c.id} type="button" className="block w-full truncate rounded px-2 py-1 text-left hover:bg-surface2" onClick={() => add(c.id)}>{c.title}</button>
          ))}
          {cases === null && !msg && <div className="px-2 py-1 text-muted">Loading…</div>}
          {msg && <div className="px-2 py-1 text-muted">{msg}{msg === 'Added.' && <button type="button" className="ml-2 underline" onClick={() => { location.hash = 'diagnose/analysis' }}>open Investigations</button>}</div>}
        </div>
      )}
    </span>
  )
}
